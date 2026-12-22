package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHTTPListenAddr      = ":8080"
	DefaultPublicServerURL     = "http://localhost:8080"
	DefaultRedisAddr           = "localhost:6379"
	DefaultRedisKeyPrefix      = "notifyme:"
	DefaultDedupTTL            = 24 * time.Hour
	DefaultDedupLockTTL        = 60 * time.Second
	DefaultMaxUploadMB         = int64(25)
	DefaultTelegramPollTimeout = 30 * time.Second
)

// Config holds runtime configuration for notifyme-server.
type Config struct {
	TelegramBotToken    string
	PublicServerURL     string
	HTTPListenAddr      string
	RedisAddr           string
	RedisPassword       string
	RedisDB             int
	RedisKeyPrefix      string
	DedupTTL            time.Duration
	DedupLockTTL        time.Duration
	AllowedUserIDs      map[int64]struct{}
	AllowedChatIDs      map[int64]struct{}
	MaxUploadMB         int64
	TelegramPollTimeout time.Duration
}

// LoadFromEnv loads server configuration from environment variables.
func LoadFromEnv() (Config, error) {
	cfg := Config{
		TelegramBotToken:    strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		PublicServerURL:     strings.TrimRight(envOrDefault("PUBLIC_SERVER_URL", DefaultPublicServerURL), "/"),
		HTTPListenAddr:      envOrDefault("HTTP_LISTEN_ADDR", DefaultHTTPListenAddr),
		RedisAddr:           envOrDefault("REDIS_ADDR", DefaultRedisAddr),
		RedisPassword:       os.Getenv("REDIS_PASSWORD"),
		RedisKeyPrefix:      envOrDefault("REDIS_KEY_PREFIX", DefaultRedisKeyPrefix),
		DedupTTL:            DefaultDedupTTL,
		DedupLockTTL:        DefaultDedupLockTTL,
		MaxUploadMB:         DefaultMaxUploadMB,
		TelegramPollTimeout: DefaultTelegramPollTimeout,
	}

	if cfg.TelegramBotToken == "" {
		return Config{}, fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
	}

	if rawDB := strings.TrimSpace(os.Getenv("REDIS_DB")); rawDB != "" {
		db, err := strconv.Atoi(rawDB)
		if err != nil || db < 0 {
			return Config{}, fmt.Errorf("invalid REDIS_DB %q: must be a non-negative integer", rawDB)
		}
		cfg.RedisDB = db
	}

	if rawTTL := strings.TrimSpace(os.Getenv("DEDUP_TTL")); rawTTL != "" {
		d, err := time.ParseDuration(rawTTL)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid DEDUP_TTL %q: must be a positive duration", rawTTL)
		}
		cfg.DedupTTL = d
	}

	if rawMaxMB := strings.TrimSpace(os.Getenv("MAX_UPLOAD_MB")); rawMaxMB != "" {
		mb, err := strconv.ParseInt(rawMaxMB, 10, 64)
		if err != nil || mb <= 0 {
			return Config{}, fmt.Errorf("invalid MAX_UPLOAD_MB %q: must be a positive integer", rawMaxMB)
		}
		cfg.MaxUploadMB = mb
	}

	if rawPoll := strings.TrimSpace(os.Getenv("TELEGRAM_POLL_TIMEOUT")); rawPoll != "" {
		d, err := time.ParseDuration(rawPoll)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("invalid TELEGRAM_POLL_TIMEOUT %q: must be a positive duration", rawPoll)
		}
		cfg.TelegramPollTimeout = d
	}

	var err error
	cfg.AllowedUserIDs, err = parseIDSet(os.Getenv("ALLOWED_USER_IDS"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid ALLOWED_USER_IDS: %w", err)
	}

	cfg.AllowedChatIDs, err = parseIDSet(os.Getenv("ALLOWED_CHAT_IDS"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid ALLOWED_CHAT_IDS: %w", err)
	}

	return cfg, nil
}

// IsAllowed returns true if the user or chat is permitted to register/rotate/revoke keys.
// When neither allowlist is configured, registration is open by default.
func (c Config) IsAllowed(userID, chatID int64) bool {
	if len(c.AllowedUserIDs) == 0 && len(c.AllowedChatIDs) == 0 {
		return true
	}
	if _, ok := c.AllowedUserIDs[userID]; ok {
		return true
	}
	if _, ok := c.AllowedChatIDs[chatID]; ok {
		return true
	}
	return false
}

// MaxUploadBytes returns the configured maximum HTTP request body size in bytes.
func (c Config) MaxUploadBytes() int64 {
	mb := c.MaxUploadMB
	if mb <= 0 {
		mb = DefaultMaxUploadMB
	}
	return mb << 20
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseIDSet(raw string) (map[int64]struct{}, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make(map[int64]struct{})
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid integer ID %q: %w", part, err)
		}
		out[id] = struct{}{}
	}
	return out, nil
}
