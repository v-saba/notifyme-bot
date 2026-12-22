package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"notifyme-bot/server/internal/config"
	"notifyme-bot/server/internal/store"
	"notifyme-bot/server/internal/telegram"
)

type deliveredNotification struct {
	chatID int64
	text   string
	photos []telegram.PhotoAttachment
}

type fakeNotifier struct {
	err       error
	delivered []deliveredNotification
}

func (f *fakeNotifier) SendNotification(_ context.Context, chatID int64, text string, photos []telegram.PhotoAttachment) error {
	if f.err != nil {
		return f.err
	}
	f.delivered = append(f.delivered, deliveredNotification{
		chatID: chatID,
		text:   text,
		photos: photos,
	})
	return nil
}

func setupTestAPI(t *testing.T) (*Server, *store.RedisStore, *fakeNotifier, string) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	st := store.NewRedisStore(rdb, "notifyme:")
	rawKey, _, err := st.CreateOrRotateAPIKey(context.Background(), store.KeyRecord{
		ChatID:    4242,
		ChatType:  "private",
		ChatTitle: "Alice",
		CreatedBy: 4242,
	})
	if err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	notif := &fakeNotifier{}
	cfg := config.Config{
		DedupTTL:     time.Hour,
		DedupLockTTL: 30 * time.Second,
		MaxUploadMB:  25,
	}
	return NewServer(st, notif, cfg, nil), st, notif, rawKey
}

func TestHealthz(t *testing.T) {
	srv, _, _, _ := setupTestAPI(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestNotifyJSONAndDeduplication(t *testing.T) {
	srv, _, notif, apiKey := setupTestAPI(t)
	handler := srv.Handler()
	msgUUID := "550e8400-e29b-41d4-a716-446655440000"

	doReq := func() *httptest.ResponseRecorder {
		body := bytes.NewBufferString(`{"text":"Build complete","message_id":"` + msgUUID + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", body)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Message-ID", msgUUID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// First request sends notification.
	rec1 := doReq()
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 map[string]string
	_ = json.Unmarshal(rec1.Body.Bytes(), &resp1)
	if resp1["status"] != "sent" || resp1["message_id"] != msgUUID {
		t.Fatalf("unexpected first response: %v", resp1)
	}
	if len(notif.delivered) != 1 || notif.delivered[0].chatID != 4242 || notif.delivered[0].text != "Build complete" {
		t.Fatalf("unexpected delivered notifications: %+v", notif.delivered)
	}

	// Retry with same UUID returns 200 duplicate without re-sending.
	rec2 := doReq()
	if rec2.Code != http.StatusOK {
		t.Fatalf("duplicate request expected 200, got %d", rec2.Code)
	}
	var resp2 map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2["status"] != "duplicate" {
		t.Fatalf("expected status=duplicate, got %v", resp2)
	}
	if len(notif.delivered) != 1 {
		t.Fatalf("duplicate message must not be re-delivered, count=%d", len(notif.delivered))
	}
}

func TestNotifyTelegramFailureReleasesDedupForRetry(t *testing.T) {
	srv, _, notif, apiKey := setupTestAPI(t)
	handler := srv.Handler()
	msgUUID := "660e8400-e29b-41d4-a716-446655440001"

	send := func() *httptest.ResponseRecorder {
		body := bytes.NewBufferString(`{"text":"Retry me"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", body)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Message-ID", msgUUID)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// First attempt fails at Telegram -> 502 and dedup key released.
	notif.err = errors.New("telegram timeout")
	rec1 := send()
	if rec1.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on telegram failure, got %d", rec1.Code)
	}

	// Second attempt with the SAME UUID succeeds.
	notif.err = nil
	rec2 := send()
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected retry to succeed with 200, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp)
	if resp["status"] != "sent" {
		t.Fatalf("expected status=sent on retry after failure, got %v", resp)
	}
	if len(notif.delivered) != 1 {
		t.Fatalf("expected 1 delivered notification, got %d", len(notif.delivered))
	}
}

func TestNotifyMultipartWithImages(t *testing.T) {
	srv, _, notif, apiKey := setupTestAPI(t)
	handler := srv.Handler()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("text", "Benchmark plots")
	_ = w.WriteField("message_id", "770e8400-e29b-41d4-a716-446655440002")
	part1, _ := w.CreateFormFile("image", "cpu.png")
	_, _ = part1.Write([]byte("\x89PNG\r\n\x1a\nfake1"))
	part2, _ := w.CreateFormFile("image", "mem.png")
	_, _ = part2.Write([]byte("\x89PNG\r\n\x1a\nfake2"))
	_ = w.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", &buf)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(notif.delivered) != 1 || len(notif.delivered[0].photos) != 2 {
		t.Fatalf("expected 1 notification with 2 photos, got %+v", notif.delivered)
	}
}

func TestNotifyValidationAndAuthErrors(t *testing.T) {
	srv, _, _, apiKey := setupTestAPI(t)
	handler := srv.Handler()

	// Missing auth -> 401.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", bytes.NewBufferString(`{"text":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("missing auth: got %d want 401", rec.Code)
	}

	// Invalid UUID -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notify", bytes.NewBufferString(`{"text":"hi","message_id":"not-a-uuid"}`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid uuid: got %d want 400", rec.Code)
	}

	// Mismatched header and body UUID -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notify", bytes.NewBufferString(`{"text":"hi","message_id":"550e8400-e29b-41d4-a716-446655440000"}`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Message-ID", "660e8400-e29b-41d4-a716-446655440000")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("mismatched uuid: got %d want 400", rec.Code)
	}

	// Empty payload -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notify", bytes.NewBufferString(`{"text":"   "}`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty text: got %d want 400", rec.Code)
	}

	// Unsupported content type -> 415.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notify", bytes.NewBufferString(`hello`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("unsupported content-type: got %d want 415", rec.Code)
	}
}
