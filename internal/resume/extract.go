package resume

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxFile = 5 << 20
const maxText = 1 << 20

var (
	ErrFormat = errors.New("supported formats are PDF, DOCX and UTF-8 TXT")
	ErrEmpty  = errors.New("no readable text")
	ErrSize   = errors.New("resume exceeds size limit")
)

func Extract(ctx context.Context, filename string, data []byte) (string, error) {
	if len(data) > MaxFile {
		return "", ErrSize
	}
	var text string
	switch strings.ToLower(path.Ext(filename)) {
	case ".txt":
		data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", ErrFormat
		}
		text = string(data)
	case ".docx":
		value, err := docx(data)
		if err != nil {
			return "", err
		}
		text = value
	case ".pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return "", ErrFormat
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-", "-")
		cmd.Stdin = bytes.NewReader(data)
		out := limitedOutput{}
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return "", errors.New("could not extract PDF text")
		}
		text = out.String()
	default:
		return "", ErrFormat
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ErrEmpty
	}
	return text, nil
}

type limitedOutput struct{ bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxText {
		return 0, ErrSize
	}
	return b.Buffer.Write(p)
}

func docx(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrFormat
	}
	for _, file := range archive.File {
		if file.Name != "word/document.xml" {
			continue
		}
		if file.UncompressedSize64 > maxText*2 {
			return "", ErrSize
		}
		reader, err := file.Open()
		if err != nil {
			return "", ErrFormat
		}
		defer reader.Close()
		decoder := xml.NewDecoder(io.LimitReader(reader, maxText*2+1))
		decoder.CharsetReader = nil
		var result strings.Builder
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				return result.String(), nil
			}
			if err != nil || decoder.InputOffset() > maxText*2 {
				return "", ErrFormat
			}
			switch element := token.(type) {
			case xml.StartElement:
				if element.Name.Local == "t" {
					var text string
					if err := decoder.DecodeElement(&text, &element); err != nil {
						return "", ErrFormat
					}
					result.WriteString(text)
				}
			case xml.EndElement:
				if element.Name.Local == "p" {
					result.WriteByte('\n')
				}
			}
		}
	}
	return "", ErrFormat
}

var privateLines = regexp.MustCompile(`(?im)^\s*(?:фио|имя|дата рождения|домашний адрес|адрес|контакты|телефон|телеграм|full name|name|date of birth|address|contacts|phone|e-mail|email|telegram)\s*:[^\r\n]*`)
var contacts = []struct {
	pattern *regexp.Regexp
}{
	{regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)},
	{regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>]+|(?:t\.me|github\.com|linkedin\.com)/[^\s<>]+`)},
	{regexp.MustCompile(`(?:\+\d{1,3}|[87])[ \t.\-()]*\d{3}[ \t.\-()]*\d{3}[ \t.\-()]*\d{2}[ \t.\-()]*\d{2}\b`)},
	{regexp.MustCompile(`@[a-zA-Z0-9_]{3,}`)},
}

func Redact(text string) string {
	text = privateLines.ReplaceAllString(text, "")
	for _, contact := range contacts {
		text = contact.pattern.ReplaceAllString(text, "[контакт удалён]")
	}
	return strings.TrimSpace(text)
}
