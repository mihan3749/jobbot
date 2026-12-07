package resume

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestExtractAndRedact(t *testing.T) {
	t.Run("TXT", func(t *testing.T) {
		text, err := Extract(context.Background(), "resume.TXT",
			[]byte("\xef\xbb\xbfИмя: Тестовый Пользователь\nGo developer, Go and PostgreSQL\nmail@example.org +7 999 123-45-67 https://example.org"))
		if err != nil {
			t.Fatal(err)
		}
		clean := Redact(text)
		for _, value := range []string{"Тестовый Пользователь", "mail@example.org", "123-45-67", "https://example.org"} {
			if strings.Contains(clean, value) {
				t.Errorf("contact remains: %s", value)
			}
		}
		if !strings.Contains(clean, "Go developer") {
			t.Error("professional text was removed")
		}
	})
	t.Run("DOCX", func(t *testing.T) {
		var data bytes.Buffer
		archive := zip.NewWriter(&data)
		file, err := archive.Create("word/document.xml")
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Backend Go</w:t></w:r></w:p><w:p><w:r><w:t>PostgreSQL</w:t></w:r></w:p></w:body></w:document>`))
		if err != nil {
			t.Fatal(err)
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		text, err := Extract(context.Background(), "resume.docx", data.Bytes())
		if err != nil || text != "Backend Go\nPostgreSQL" {
			t.Fatalf("text %q error %v", text, err)
		}
	})
	t.Run("PDF", func(t *testing.T) {
		if _, err := exec.LookPath("pdftotext"); err != nil {
			t.Skip("pdftotext is unavailable")
		}
		text, err := Extract(context.Background(), "resume.pdf", pdfFixture())
		if err != nil || !strings.Contains(text, "Go developer") {
			t.Fatalf("text %q error %v", text, err)
		}
	})
}

func pdfFixture() []byte {
	stream := "BT /F1 14 Tf 50 700 Td (Go developer) Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var file bytes.Buffer
	file.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, object := range objects {
		offsets = append(offsets, file.Len())
		fmt.Fprintf(&file, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := file.Len()
	fmt.Fprintf(&file, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&file, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&file, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return file.Bytes()
}
