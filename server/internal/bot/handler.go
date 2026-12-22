package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"notifyme-bot/server/internal/config"
	"notifyme-bot/server/internal/store"
	"notifyme-bot/server/internal/telegram"
)

// BotClient defines the Telegram operations required by the command handler.
type BotClient interface {
	GetMe(ctx context.Context) (*telegram.User, error)
	GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]telegram.Update, error)
	SendMessage(ctx context.Context, chatID int64, text string) error
	SendDocument(ctx context.Context, chatID int64, filename string, data []byte, caption string) error
}

// Handler processes Telegram bot commands and runs the long-polling loop.
type Handler struct {
	store       store.Store
	tg          BotClient
	cfg         config.Config
	botUsername string
	logger      *slog.Logger
}

// NewHandler creates a new Telegram command handler.
func NewHandler(st store.Store, tg BotClient, cfg config.Config, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		store:  st,
		tg:     tg,
		cfg:    cfg,
		logger: logger,
	}
}

// SetBotUsername sets the bot username used for matching /command@BotUsername in groups.
func (h *Handler) SetBotUsername(username string) {
	h.botUsername = strings.TrimPrefix(strings.TrimSpace(username), "@")
}

// RunPolling connects to Telegram via getMe and polls updates until ctx is cancelled.
func (h *Handler) RunPolling(ctx context.Context) error {
	if me, err := h.tg.GetMe(ctx); err != nil {
		h.logger.Warn("telegram getMe failed; group @mention filtering disabled until resolved", "error", err)
	} else {
		h.SetBotUsername(me.Username)
		h.logger.Info("telegram bot connected", "username", me.Username, "bot_id", me.ID)
	}

	var offset int64
	timeoutSec := int(h.cfg.TelegramPollTimeout / time.Second)
	if timeoutSec <= 0 {
		timeoutSec = 30
	}

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		updates, err := h.tg.GetUpdates(ctx, offset, timeoutSec)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			h.logger.Error("telegram getUpdates failed", "error", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second

		for _, upd := range updates {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			h.HandleUpdate(ctx, upd)
		}
	}
}

// HandleUpdate dispatches a single Telegram update.
func (h *Handler) HandleUpdate(ctx context.Context, upd telegram.Update) {
	if upd.Message == nil || strings.TrimSpace(upd.Message.Text) == "" {
		return
	}
	msg := upd.Message
	cmd, ok := ParseCommand(msg.Text, h.botUsername)
	if !ok {
		return
	}

	var userID int64
	if msg.From != nil {
		userID = msg.From.ID
	}

	switch cmd {
	case "start":
		h.handleStart(ctx, msg, userID)
	case "rotate":
		h.handleRotate(ctx, msg, userID)
	case "revoke":
		h.handleRevoke(ctx, msg, userID)
	case "status":
		h.handleStatus(ctx, msg)
	case "help":
		h.handleHelp(ctx, msg)
	}
}

func (h *Handler) handleStart(ctx context.Context, msg *telegram.Message, userID int64) {
	if !h.cfg.IsAllowed(userID, msg.Chat.ID) {
		h.reply(ctx, msg.Chat.ID, "You are not authorized to register with this NotifyMe bot instance.")
		return
	}

	_, err := h.store.GetChatKeyHash(ctx, msg.Chat.ID)
	if err == nil {
		h.reply(ctx, msg.Chat.ID, fmt.Sprintf(
			"This chat already has an active NotifyMe API key.\n\nChat ID: %d\nServer: %s\n\nFor security, existing API keys cannot be retrieved. Use /rotate to issue a new key (invalidating the current one) or /revoke to disable notifications.",
			msg.Chat.ID,
			h.cfg.PublicServerURL,
		))
		return
	}
	if !errors.Is(err, store.ErrKeyNotFound) {
		h.logger.Error("failed checking existing chat key", "chat_id", msg.Chat.ID, "error", err)
		h.reply(ctx, msg.Chat.ID, "Internal error checking registration status. Please try again later.")
		return
	}

	h.issueAndSendCredentials(ctx, msg, userID, false)
}

func (h *Handler) handleRotate(ctx context.Context, msg *telegram.Message, userID int64) {
	if !h.cfg.IsAllowed(userID, msg.Chat.ID) {
		h.reply(ctx, msg.Chat.ID, "You are not authorized to manage API keys on this NotifyMe bot instance.")
		return
	}
	h.issueAndSendCredentials(ctx, msg, userID, true)
}

func (h *Handler) handleRevoke(ctx context.Context, msg *telegram.Message, userID int64) {
	if !h.cfg.IsAllowed(userID, msg.Chat.ID) {
		h.reply(ctx, msg.Chat.ID, "You are not authorized to manage API keys on this NotifyMe bot instance.")
		return
	}
	revoked, err := h.store.RevokeChatAPIKey(ctx, msg.Chat.ID)
	if err != nil {
		h.logger.Error("failed revoking chat key", "chat_id", msg.Chat.ID, "error", err)
		h.reply(ctx, msg.Chat.ID, "Internal error revoking API key. Please try again later.")
		return
	}
	if !revoked {
		h.reply(ctx, msg.Chat.ID, "No active API key is currently configured for this chat.")
		return
	}
	h.reply(ctx, msg.Chat.ID, "API key revoked. Notifications to this chat are now disabled until you run /start.")
}

func (h *Handler) handleStatus(ctx context.Context, msg *telegram.Message) {
	_, err := h.store.GetChatKeyHash(ctx, msg.Chat.ID)
	status := "active"
	if errors.Is(err, store.ErrKeyNotFound) {
		status = "not configured (run /start to generate an API key)"
	} else if err != nil {
		h.logger.Error("failed checking status", "chat_id", msg.Chat.ID, "error", err)
		h.reply(ctx, msg.Chat.ID, "Internal error checking status.")
		return
	}

	h.reply(ctx, msg.Chat.ID, fmt.Sprintf(
		"NotifyMe Status\nChat ID: %d\nChat Type: %s\nAPI Key: %s\nServer: %s",
		msg.Chat.ID,
		msg.Chat.Type,
		status,
		h.cfg.PublicServerURL,
	))
}

func (h *Handler) handleHelp(ctx context.Context, msg *telegram.Message) {
	h.reply(ctx, msg.Chat.ID, strings.TrimSpace(`
NotifyMe Bot Commands:
/start  - Register this chat and generate an API key + notifyme.conf
/rotate - Replace the active API key with a new one
/revoke - Disable notifications by revoking the active API key
/status - Show registration status and server address
/help   - Show this help message

CLI Examples:
notifyme -t "Build complete"
notifyme -t "Results" -i plot.png
notifyme -- make -j8
notifyme
`))
}

func (h *Handler) issueAndSendCredentials(ctx context.Context, msg *telegram.Message, userID int64, rotated bool) {
	rawKey, _, err := h.store.CreateOrRotateAPIKey(ctx, store.KeyRecord{
		ChatID:    msg.Chat.ID,
		ChatType:  msg.Chat.Type,
		ChatTitle: msg.Chat.DisplayTitle(),
		CreatedBy: userID,
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		h.logger.Error("failed creating api key", "chat_id", msg.Chat.ID, "error", err)
		h.reply(ctx, msg.Chat.ID, "Internal error generating API key. Please try again later.")
		return
	}

	header := "NotifyMe is ready for this chat!"
	if rotated {
		header = "Your NotifyMe API key has been rotated. Any previous key is now invalid."
	}

	groupNote := ""
	if msg.Chat.Type == "group" || msg.Chat.Type == "supergroup" {
		groupNote = "\n\nNote: This key is visible to members of this group. Use /rotate or /revoke at any time."
	}

	instructions := fmt.Sprintf(
		"%s\n\nOption 1 - Environment variables:\nexport SERVER_ADDRESS=%q\nexport API_KEY=%q\n\nOption 2 - Save the attached notifyme.conf file to:\n~/.config/notifyme.conf\nchmod 600 ~/.config/notifyme.conf\n\nTest it with:\nnotifyme -t \"Hello from notifyme!\"%s",
		header,
		h.cfg.PublicServerURL,
		rawKey,
		groupNote,
	)

	h.reply(ctx, msg.Chat.ID, instructions)

	confContent := BuildConfigFile(rawKey, h.cfg.PublicServerURL)
	if err := h.tg.SendDocument(ctx, msg.Chat.ID, "notifyme.conf", []byte(confContent), "Save to ~/.config/notifyme.conf"); err != nil {
		h.logger.Error("failed sending notifyme.conf document", "chat_id", msg.Chat.ID, "error", err)
	}
}

func (h *Handler) reply(ctx context.Context, chatID int64, text string) {
	if err := h.tg.SendMessage(ctx, chatID, text); err != nil {
		h.logger.Error("failed sending telegram reply", "chat_id", chatID, "error", err)
	}
}

// BuildConfigFile formats a ready-to-save notifyme.conf payload.
func BuildConfigFile(apiKey, serverAddress string) string {
	return fmt.Sprintf("# NotifyMe configuration (~/.config/notifyme.conf)\nAPI_KEY=%s\nSERVER_ADDRESS=%s\n", apiKey, serverAddress)
}

// ParseCommand extracts a slash command, enforcing @BotUsername matching when present.
func ParseCommand(text, botUsername string) (string, bool) {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", false
	}
	token := strings.TrimPrefix(fields[0], "/")
	if token == "" {
		return "", false
	}
	cmd, mention, hasMention := strings.Cut(token, "@")
	if cmd == "" {
		return "", false
	}
	if hasMention && botUsername != "" && !strings.EqualFold(mention, botUsername) {
		return "", false
	}
	return strings.ToLower(cmd), true
}
