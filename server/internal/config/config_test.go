package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "123:test-token")
	t.Setenv("PUBLIC_SERVER_URL", "")
	t.Setenv("HTTP_LISTEN_ADDR", "")
	t.Setenv("REDIS_ADDR", "")
	t.Setenv("REDIS_DB", "")
	t.Setenv("DEDUP_TTL", "")
	t.Setenv("MAX_UPLOAD_MB", "")
	t.Setenv("ALLOWED_USER_IDS", "")
	t.Setenv("ALLOWED_CHAT_IDS", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv returned unexpected error: %v", err)
	}
	if cfg.TelegramBotToken != "123:test-token" {
		t.Errorf("unexpected token: %q", cfg.TelegramBotToken)
	}
	if cfg.PublicServerURL != DefaultPublicServerURL {
		t.Errorf("expected default PublicServerURL %q, got %q", DefaultPublicServerURL, cfg.PublicServerURL)
	}
	if cfg.DedupTTL != 24*time.Hour {
		t.Errorf("expected 24h DedupTTL, got %v", cfg.DedupTTL)
	}
	if !cfg.IsAllowed(999, -100123) {
		t.Errorf("expected open registration when allowlists are unset")
	}
}

func TestLoadFromEnvMissingToken(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("expected error when TELEGRAM_BOT_TOKEN is missing")
	}
}

func TestAllowlists(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "123:test-token")
	t.Setenv("PUBLIC_SERVER_URL", "https://notify.example.com/")
	t.Setenv("ALLOWED_USER_IDS", "1001, 1002")
	t.Setenv("ALLOWED_CHAT_IDS", "-5001")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv failed: %v", err)
	}
	if cfg.PublicServerURL != "https://notify.example.com" {
		t.Errorf("expected trailing slash trimmed, got %q", cfg.PublicServerURL)
	}
	if !cfg.IsAllowed(1001, 9999) {
		t.Error("expected allowed user to pass")
	}
	if !cfg.IsAllowed(9999, -5001) {
		t.Error("expected allowed chat to pass")
	}
	if cfg.IsAllowed(9999, -9999) {
		t.Error("expected unlisted user and chat to be denied")
	}
}
