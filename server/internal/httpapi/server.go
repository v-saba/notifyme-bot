package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"notifyme-bot/server/internal/config"
	"notifyme-bot/server/internal/store"
	"notifyme-bot/server/internal/telegram"
)

const (
	MaxImagesPerRequest = 10
	MaxSingleImageBytes = 10 << 20 // 10 MiB (Telegram sendPhoto limit)
)

var uuidRegexp = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Notifier delivers parsed notifications to Telegram.
type Notifier interface {
	SendNotification(ctx context.Context, chatID int64, text string, photos []telegram.PhotoAttachment) error
}

// Server serves the NotifyMe HTTP API.
type Server struct {
	store    store.Store
	notifier Notifier
	cfg      config.Config
	logger   *slog.Logger
}

// NewServer constructs an HTTP API server.
func NewServer(st store.Store, notifier Notifier, cfg config.Config, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		store:    st,
		notifier: notifier,
		cfg:      cfg,
		logger:   logger,
	}
}

// Handler returns the configured http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("POST /api/v1/notify", s.handleNotify)
	return mux
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "degraded",
			"redis":  "unreachable",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"redis":  "ok",
	})
}

type jsonNotifyRequest struct {
	Text      string `json:"text"`
	MessageID string `json:"message_id"`
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := parseBearerToken(r.Header.Get("Authorization"))
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing or malformed Authorization bearer token")
		return
	}

	rec, err := s.store.LookupAPIKey(r.Context(), apiKey)
	if errors.Is(err, store.ErrKeyNotFound) {
		writeError(w, http.StatusUnauthorized, "invalid API key")
		return
	}
	if err != nil {
		s.logger.Error("redis lookup failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes())

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json or multipart/form-data")
		return
	}

	var (
		text      string
		bodyMsgID string
		photos    []telegram.PhotoAttachment
	)

	switch mediaType {
	case "application/json":
		var payload jsonNotifyRequest
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&payload); err != nil {
			if isMaxBytesError(err) {
				writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds maximum upload size")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		text = payload.Text
		bodyMsgID = strings.TrimSpace(payload.MessageID)

	case "multipart/form-data":
		var status int
		var msg string
		text, bodyMsgID, photos, status, msg = s.parseMultipart(r)
		if status != 0 {
			writeError(w, status, msg)
			return
		}

	default:
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json or multipart/form-data")
		return
	}

	headerMsgID := strings.TrimSpace(r.Header.Get("X-Message-ID"))
	if headerMsgID != "" && bodyMsgID != "" && !strings.EqualFold(headerMsgID, bodyMsgID) {
		writeError(w, http.StatusBadRequest, "X-Message-ID header and message_id field do not match")
		return
	}

	clientMsgID := headerMsgID
	if clientMsgID == "" {
		clientMsgID = bodyMsgID
	}

	if clientMsgID != "" && !isValidUUID(clientMsgID) {
		writeError(w, http.StatusBadRequest, "message_id must be a valid canonical UUID")
		return
	}

	if strings.TrimSpace(text) == "" && len(photos) == 0 {
		writeError(w, http.StatusBadRequest, "notification must include non-empty text or at least one image")
		return
	}

	responseMsgID := strings.ToLower(clientMsgID)
	dedupActive := responseMsgID != ""
	if !dedupActive {
		responseMsgID = newUUIDv4()
	}

	if dedupActive {
		acquired, err := s.store.AcquireDedup(r.Context(), rec.KeyHash, responseMsgID, s.cfg.DedupLockTTL)
		if err != nil {
			s.logger.Error("redis dedup acquire failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "storage unavailable")
			return
		}
		if !acquired {
			writeJSON(w, http.StatusOK, map[string]string{
				"status":     "duplicate",
				"message_id": responseMsgID,
			})
			return
		}
	}

	if err := s.notifier.SendNotification(r.Context(), rec.ChatID, text, photos); err != nil {
		s.logger.Error("telegram delivery failed", "chat_id", rec.ChatID, "message_id", responseMsgID, "error", err)
		if dedupActive {
			if relErr := s.store.ReleaseDedup(context.Background(), rec.KeyHash, responseMsgID); relErr != nil {
				s.logger.Warn("failed releasing dedup key after telegram error", "error", relErr)
			}
		}
		writeError(w, http.StatusBadGateway, "failed to deliver notification to Telegram")
		return
	}

	if dedupActive {
		if err := s.store.CommitDedup(r.Context(), rec.KeyHash, responseMsgID, s.cfg.DedupTTL); err != nil {
			s.logger.Warn("failed committing dedup TTL after delivery", "error", err)
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":     "sent",
		"message_id": responseMsgID,
	})
}

func (s *Server) parseMultipart(r *http.Request) (text string, msgID string, photos []telegram.PhotoAttachment, errStatus int, errMsg string) {
	if err := r.ParseMultipartForm(s.cfg.MaxUploadBytes()); err != nil {
		if isMaxBytesError(err) {
			return "", "", nil, http.StatusRequestEntityTooLarge, "request body exceeds maximum upload size"
		}
		return "", "", nil, http.StatusBadRequest, "invalid multipart/form-data payload"
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	text = r.FormValue("text")
	msgID = strings.TrimSpace(r.FormValue("message_id"))

	if r.MultipartForm == nil {
		return text, msgID, nil, 0, ""
	}
	files := r.MultipartForm.File["image"]
	if len(files) > MaxImagesPerRequest {
		return "", "", nil, http.StatusBadRequest, fmt.Sprintf("at most %d images are allowed per notification", MaxImagesPerRequest)
	}

	photos = make([]telegram.PhotoAttachment, 0, len(files))
	for _, fh := range files {
		if fh.Size > MaxSingleImageBytes {
			return "", "", nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("image %q exceeds 10 MiB limit", fh.Filename)
		}
		f, err := fh.Open()
		if err != nil {
			return "", "", nil, http.StatusBadRequest, "failed reading uploaded image"
		}
		data, readErr := io.ReadAll(io.LimitReader(f, MaxSingleImageBytes+1))
		f.Close()
		if readErr != nil {
			return "", "", nil, http.StatusBadRequest, "failed reading uploaded image"
		}
		if int64(len(data)) > MaxSingleImageBytes {
			return "", "", nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("image %q exceeds 10 MiB limit", fh.Filename)
		}
		if len(data) == 0 {
			return "", "", nil, http.StatusBadRequest, fmt.Sprintf("image %q is empty", fh.Filename)
		}

		ct := fh.Header.Get("Content-Type")
		if ct == "" {
			ct = http.DetectContentType(data)
		}
		photos = append(photos, telegram.PhotoAttachment{
			Filename:    fh.Filename,
			ContentType: ct,
			Data:        data,
		})
	}
	return text, msgID, photos, 0, ""
}

func parseBearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func isValidUUID(v string) bool {
	return uuidRegexp.MatchString(v)
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func isMaxBytesError(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
