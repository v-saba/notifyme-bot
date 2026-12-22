package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	DefaultBaseURL     = "https://api.telegram.org"
	MaxMessageRunes    = 4096
	MaxCaptionRunes    = 1024
	MaxMediaGroupItems = 10
)

// User represents a Telegram user or bot.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// Chat represents a Telegram private chat, group, or supergroup.
type Chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

// DisplayTitle returns a human-readable chat name for metadata storage.
func (c Chat) DisplayTitle() string {
	if c.Title != "" {
		return c.Title
	}
	if c.Username != "" {
		return "@" + c.Username
	}
	if c.FirstName != "" {
		return c.FirstName
	}
	return strconv.FormatInt(c.ID, 10)
}

// Message represents an incoming Telegram message.
type Message struct {
	MessageID int64  `json:"message_id"`
	From      *User  `json:"from"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text"`
}

// Update represents an incoming Telegram update from getUpdates.
type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

// PhotoAttachment holds an image to send to Telegram.
type PhotoAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Client communicates with the Telegram Bot API over HTTPS.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	pollClient *http.Client
}

// NewClient creates a new Telegram Bot API client.
func NewClient(token string) *Client {
	return &Client{
		baseURL: DefaultBaseURL,
		token:   token,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		pollClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// WithBaseURL overrides the Telegram Bot API base URL (primarily for testing).
func (c *Client) WithBaseURL(baseURL string) *Client {
	c.baseURL = strings.TrimRight(baseURL, "/")
	return c
}

func (c *Client) methodURL(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
}

// GetMe returns basic information about the bot.
func (c *Client) GetMe(ctx context.Context) (*User, error) {
	var user User
	if err := c.doJSON(ctx, c.httpClient, "getMe", nil, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

// GetUpdates long-polls Telegram for incoming updates.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]Update, error) {
	payload := map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"message"},
	}
	pollClient := c.pollClient
	if timeoutSec > 0 && time.Duration(timeoutSec+15)*time.Second > pollClient.Timeout {
		pollClient = &http.Client{Timeout: time.Duration(timeoutSec+15) * time.Second}
	}
	var updates []Update
	if err := c.doJSON(ctx, pollClient, "getUpdates", payload, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

// SendMessage sends a plain-text Telegram message.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	return c.doJSON(ctx, c.httpClient, "sendMessage", payload, nil)
}

// SendPhoto sends a single image with an optional caption.
func (c *Client) SendPhoto(ctx context.Context, chatID int64, photo PhotoAttachment, caption string) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
		return err
	}
	if caption != "" {
		if err := writer.WriteField("caption", caption); err != nil {
			return err
		}
	}
	if err := writeFilePart(writer, "photo", photo.Filename, photo.ContentType, photo.Data); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}

	return c.doMultipart(ctx, "sendPhoto", &body, writer.FormDataContentType())
}

// SendMediaGroup sends 2 to 10 images as a Telegram album, attaching caption to the first item.
func (c *Client) SendMediaGroup(ctx context.Context, chatID int64, photos []PhotoAttachment, caption string) error {
	if len(photos) < 2 || len(photos) > MaxMediaGroupItems {
		return fmt.Errorf("sendMediaGroup requires 2..%d photos, got %d", MaxMediaGroupItems, len(photos))
	}

	type inputMediaPhoto struct {
		Type    string `json:"type"`
		Media   string `json:"media"`
		Caption string `json:"caption,omitempty"`
	}

	media := make([]inputMediaPhoto, len(photos))
	for i := range photos {
		item := inputMediaPhoto{
			Type:  "photo",
			Media: fmt.Sprintf("attach://photo%d", i),
		}
		if i == 0 && caption != "" {
			item.Caption = caption
		}
		media[i] = item
	}

	mediaJSON, err := json.Marshal(media)
	if err != nil {
		return err
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
		return err
	}
	if err := writer.WriteField("media", string(mediaJSON)); err != nil {
		return err
	}
	for i, p := range photos {
		fieldName := fmt.Sprintf("photo%d", i)
		if err := writeFilePart(writer, fieldName, p.Filename, p.ContentType, p.Data); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}

	return c.doMultipart(ctx, "sendMediaGroup", &body, writer.FormDataContentType())
}

// SendDocument sends a file (such as notifyme.conf) to a Telegram chat.
func (c *Client) SendDocument(ctx context.Context, chatID int64, filename string, data []byte, caption string) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
		return err
	}
	if caption != "" {
		if err := writer.WriteField("caption", caption); err != nil {
			return err
		}
	}
	if err := writeFilePart(writer, "document", filename, "text/plain", data); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}

	return c.doMultipart(ctx, "sendDocument", &body, writer.FormDataContentType())
}

// SendNotification dispatches text and/or images according to Telegram size rules.
func (c *Client) SendNotification(ctx context.Context, chatID int64, text string, photos []PhotoAttachment) error {
	switch len(photos) {
	case 0:
		return c.sendChunkedText(ctx, chatID, text)
	case 1:
		if text != "" && utf8.RuneCountInString(text) <= MaxCaptionRunes {
			return c.SendPhoto(ctx, chatID, photos[0], text)
		}
		if err := c.SendPhoto(ctx, chatID, photos[0], ""); err != nil {
			return err
		}
		if text != "" {
			return c.sendChunkedText(ctx, chatID, text)
		}
		return nil
	default:
		if text != "" && utf8.RuneCountInString(text) <= MaxCaptionRunes {
			return c.SendMediaGroup(ctx, chatID, photos, text)
		}
		if err := c.SendMediaGroup(ctx, chatID, photos, ""); err != nil {
			return err
		}
		if text != "" {
			return c.sendChunkedText(ctx, chatID, text)
		}
		return nil
	}
}

func (c *Client) sendChunkedText(ctx context.Context, chatID int64, text string) error {
	for _, chunk := range SplitText(text, MaxMessageRunes) {
		if err := c.SendMessage(ctx, chatID, chunk); err != nil {
			return err
		}
	}
	return nil
}

// SplitText splits a UTF-8 string into chunks of at most maxRunes runes, preferring newline boundaries.
func SplitText(text string, maxRunes int) []string {
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}
	runes := []rune(text)
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= maxRunes {
			chunks = append(chunks, string(runes))
			break
		}
		cut := maxRunes
		for i := maxRunes; i > maxRunes/2; i-- {
			if runes[i-1] == '\n' {
				cut = i
				break
			}
		}
		chunks = append(chunks, string(runes[:cut]))
		runes = runes[cut:]
	}
	return chunks
}

func writeFilePart(w *multipart.Writer, fieldName, filename, contentType string, data []byte) error {
	if filename == "" {
		filename = "attachment.bin"
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	safeFilename := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(filename)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, safeFilename))
	h.Set("Content-Type", contentType)
	part, err := w.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

func (c *Client) doJSON(ctx context.Context, hc *http.Client, method string, payload any, out any) error {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal %s payload: %w", method, err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.methodURL(method), bodyReader)
	if err != nil {
		return fmt.Errorf("build %s request: %w", method, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	return c.execute(hc, method, req, out)
}

func (c *Client) doMultipart(ctx context.Context, method string, body io.Reader, contentType string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.methodURL(method), body)
	if err != nil {
		return fmt.Errorf("build %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", contentType)
	return c.execute(c.httpClient, method, req, nil)
}

func (c *Client) execute(hc *http.Client, method string, req *http.Request, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("telegram %s http error: %w", method, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("telegram %s read response: %w", method, err)
	}

	var apiResp apiResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return fmt.Errorf("telegram %s decode response (status %d): %w", method, resp.StatusCode, err)
	}
	if !apiResp.OK {
		return fmt.Errorf("telegram %s api error %d: %s", method, apiResp.ErrorCode, apiResp.Description)
	}
	if out != nil && len(apiResp.Result) > 0 {
		if err := json.Unmarshal(apiResp.Result, out); err != nil {
			return fmt.Errorf("telegram %s decode result: %w", method, err)
		}
	}
	return nil
}
