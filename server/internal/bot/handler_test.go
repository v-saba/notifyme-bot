package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"notifyme-bot/server/internal/config"
	"notifyme-bot/server/internal/store"
	"notifyme-bot/server/internal/telegram"
)

type sentMessage struct {
	chatID int64
	text   string
}

type sentDocument struct {
	chatID   int64
	filename string
	data     string
}

type fakeBotClient struct {
	messages []sentMessage
	docs     []sentDocument
}

func (f *fakeBotClient) GetMe(context.Context) (*telegram.User, error) {
	return &telegram.User{ID: 1, IsBot: true, Username: "NotifyMeBot"}, nil
}

func (f *fakeBotClient) GetUpdates(context.Context, int64, int) ([]telegram.Update, error) {
	return nil, nil
}

func (f *fakeBotClient) SendMessage(_ context.Context, chatID int64, text string) error {
	f.messages = append(f.messages, sentMessage{chatID: chatID, text: text})
	return nil
}

func (f *fakeBotClient) SendDocument(_ context.Context, chatID int64, filename string, data []byte, _ string) error {
	f.docs = append(f.docs, sentDocument{chatID: chatID, filename: filename, data: string(data)})
	return nil
}

func newTestBotStore(t *testing.T) *store.RedisStore {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return store.NewRedisStore(rdb, "notifyme:")
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		text    string
		botName string
		wantCmd string
		wantOK  bool
	}{
		{"/start", "NotifyMeBot", "start", true},
		{"/START@notifymebot extra", "NotifyMeBot", "start", true},
		{"/start@OtherBot", "NotifyMeBot", "", false},
		{"hello world", "NotifyMeBot", "", false},
		{"/rotate", "", "rotate", true},
	}
	for _, tc := range cases {
		cmd, ok := ParseCommand(tc.text, tc.botName)
		if cmd != tc.wantCmd || ok != tc.wantOK {
			t.Errorf("ParseCommand(%q, %q) = (%q, %v), want (%q, %v)", tc.text, tc.botName, cmd, ok, tc.wantCmd, tc.wantOK)
		}
	}
}

func TestStartRotateRevokeAndGroupFlow(t *testing.T) {
	ctx := context.Background()
	st := newTestBotStore(t)
	fakeTG := &fakeBotClient{}
	cfg := config.Config{
		PublicServerURL: "https://notify.example.com",
	}

	h := NewHandler(st, fakeTG, cfg, nil)
	h.SetBotUsername("NotifyMeBot")

	// Group /start@NotifyMeBot registers key and sends notifyme.conf.
	groupUpdate := func(text string) telegram.Update {
		return telegram.Update{
			Message: &telegram.Message{
				From: &telegram.User{ID: 55},
				Chat: telegram.Chat{ID: -100999, Type: "supergroup", Title: "Ops"},
				Text: text,
			},
		}
	}

	h.HandleUpdate(ctx, groupUpdate("/start@NotifyMeBot"))
	if len(fakeTG.messages) != 1 || len(fakeTG.docs) != 1 {
		t.Fatalf("expected 1 reply and 1 config document, got msgs=%d docs=%d", len(fakeTG.messages), len(fakeTG.docs))
	}
	if fakeTG.docs[0].filename != "notifyme.conf" {
		t.Fatalf("unexpected document filename: %q", fakeTG.docs[0].filename)
	}
	if !strings.Contains(fakeTG.docs[0].data, "SERVER_ADDRESS=https://notify.example.com") || !strings.Contains(fakeTG.docs[0].data, "API_KEY=nm_") {
		t.Fatalf("unexpected notifyme.conf content:\n%s", fakeTG.docs[0].data)
	}
	if !strings.Contains(fakeTG.messages[0].text, "visible to members of this group") {
		t.Fatalf("expected group visibility warning in reply:\n%s", fakeTG.messages[0].text)
	}

	// Second /start does not expose existing key or issue another document.
	h.HandleUpdate(ctx, groupUpdate("/start"))
	if len(fakeTG.docs) != 1 {
		t.Fatalf("second /start should not send another config document")
	}
	if !strings.Contains(fakeTG.messages[1].text, "/rotate") {
		t.Fatalf("expected second /start to mention /rotate, got:\n%s", fakeTG.messages[1].text)
	}

	// /rotate generates a fresh key and sends a new config file.
	h.HandleUpdate(ctx, groupUpdate("/rotate"))
	if len(fakeTG.docs) != 2 {
		t.Fatalf("expected /rotate to send updated notifyme.conf")
	}
	if fakeTG.docs[1].data == fakeTG.docs[0].data {
		t.Fatalf("expected /rotate to produce a different API key")
	}

	// /status reports active.
	h.HandleUpdate(ctx, groupUpdate("/status"))
	if !strings.Contains(fakeTG.messages[len(fakeTG.messages)-1].text, "API Key: active") {
		t.Fatalf("expected active status, got:\n%s", fakeTG.messages[len(fakeTG.messages)-1].text)
	}

	// /revoke removes key.
	h.HandleUpdate(ctx, groupUpdate("/revoke"))
	if _, err := st.GetChatKeyHash(ctx, -100999); err != store.ErrKeyNotFound {
		t.Fatalf("expected chat key to be revoked, got err=%v", err)
	}
}

func TestAllowlistBlocksUnauthorizedUsers(t *testing.T) {
	ctx := context.Background()
	st := newTestBotStore(t)
	fakeTG := &fakeBotClient{}
	cfg := config.Config{
		PublicServerURL: "https://notify.example.com",
		AllowedUserIDs:  map[int64]struct{}{100: {}},
	}

	h := NewHandler(st, fakeTG, cfg, nil)

	// Unauthorized user 200 is denied.
	h.HandleUpdate(ctx, telegram.Update{
		Message: &telegram.Message{
			From: &telegram.User{ID: 200},
			Chat: telegram.Chat{ID: 200, Type: "private"},
			Text: "/start",
		},
	})
	if len(fakeTG.docs) != 0 {
		t.Fatal("unauthorized user must not receive credentials")
	}
	if !strings.Contains(fakeTG.messages[0].text, "not authorized") {
		t.Fatalf("expected unauthorized reply, got %q", fakeTG.messages[0].text)
	}

	// Authorized user 100 succeeds.
	h.HandleUpdate(ctx, telegram.Update{
		Message: &telegram.Message{
			From: &telegram.User{ID: 100},
			Chat: telegram.Chat{ID: 100, Type: "private"},
			Text: "/start",
		},
	})
	if len(fakeTG.docs) != 1 {
		t.Fatal("authorized user should receive notifyme.conf")
	}
}
