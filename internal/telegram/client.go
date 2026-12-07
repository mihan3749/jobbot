package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode/utf16"
)

const BaseURL = "https://api.telegram.org"

type Client struct {
	HTTP    *http.Client
	BaseURL string
	Token   string
}

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	IsBot    bool   `json:"is_bot"`
}

type Document struct {
	FileID   string `json:"file_id"`
	Filename string `json:"file_name"`
	Size     int64  `json:"file_size"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type Message struct {
	Chat     Chat      `json:"chat"`
	From     *User     `json:"from"`
	Text     string    `json:"text"`
	Document *Document `json:"document"`
}

type Callback struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	ID       int64     `json:"update_id"`
	Message  *Message  `json:"message"`
	Callback *Callback `json:"callback_query"`
}

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}

type Keyboard [][]Button

func (c Client) Me(ctx context.Context) (User, error) {
	var user User
	err := c.call(ctx, "getMe", nil, &user)
	if err == nil && !user.IsBot {
		return User{}, errors.New("Telegram getMe returned no bot")
	}
	return user, err
}

func (c Client) Updates(ctx context.Context, offset int64) ([]Update, error) {
	var updates []Update
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"},
	}, &updates)
	return updates, err
}

func (c Client) Send(ctx context.Context, chatID int64, text string, keyboard Keyboard) error {
	params := map[string]any{
		"chat_id": chatID, "text": limitMessage(text),
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if len(keyboard) > 0 {
		params["reply_markup"] = map[string]any{"inline_keyboard": keyboard}
	}
	return c.call(ctx, "sendMessage", params, nil)
}

func (c Client) Answer(ctx context.Context, callbackID string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": callbackID}, nil)
}

func (c Client) Download(ctx context.Context, fileID string, maximum int64) ([]byte, error) {
	var file struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if err := c.call(ctx, "getFile", map[string]string{"file_id": fileID}, &file); err != nil {
		return nil, err
	}
	if file.Path == "" || file.Path == "." || path.Clean(file.Path) != file.Path ||
		strings.HasPrefix(file.Path, "/") || file.Path == ".." || strings.HasPrefix(file.Path, "../") ||
		strings.ContainsAny(file.Path, "?#\\") || file.Size > maximum {
		return nil, errors.New("invalid Telegram file or file size")
	}
	address, err := url.JoinPath(c.BaseURL, "file", "bot"+c.Token, file.Path)
	if err != nil {
		return nil, errors.New("invalid Telegram file endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("invalid Telegram download request")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("Telegram download transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Telegram download HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maximum+1))
	if err != nil || int64(len(data)) > maximum {
		return nil, errors.New("Telegram file could not be downloaded within the size limit")
	}
	return data, nil
}

func (c Client) call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return errors.New("invalid Telegram parameters")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(c.BaseURL, "/")+"/bot"+c.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Telegram %s transport error", method)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram %s HTTP %d", method, resp.StatusCode)
	}
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Code   int             `json:"error_code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("invalid Telegram %s response", method)
	}
	if !envelope.OK {
		return fmt.Errorf("Telegram %s error %d", method, envelope.Code)
	}
	if result != nil {
		if err := json.Unmarshal(envelope.Result, result); err != nil {
			return fmt.Errorf("invalid Telegram %s result", method)
		}
	}
	return nil
}

func limitMessage(text string) string {
	const maximum = 4096
	units := 0
	for offset, char := range text {
		units += utf16.RuneLen(char)
		if units >= maximum {
			return text[:offset] + "…"
		}
	}
	return text
}
