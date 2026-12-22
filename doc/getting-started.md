# Getting Started

This guide walks through creating a Telegram bot, running `notifyme-server` with Redis, obtaining your API key via `/start`, and sending your first notification with `notifyme`.

## 1. Create a Telegram Bot

1. Open Telegram and message [@BotFather](https://t.me/BotFather).
2. Run `/newbot` and follow the prompts to choose a display name and username.
3. Copy the HTTP API token BotFather gives you (looks like `123456789:AAH...`).
4. *(Optional, for groups)*: Slash commands such as `/start@YourBot` work in groups even with Telegram's default privacy mode enabled. If you add the bot to a group, make sure group members can send commands.

## 2. Start the Backend (`notifyme-server` + Redis)

### Option A: Docker Compose (Recommended)

```bash
cp .env.example .env
# Edit .env and set TELEGRAM_BOT_TOKEN and PUBLIC_SERVER_URL
docker compose up --build -d
```

Verify the server and Redis are healthy:

```bash
curl http://localhost:8080/healthz
# {"redis":"ok","status":"ok"}
```

### Option B: Run Locally Without Docker

Start a local Redis instance with AOF persistence enabled, then run the Go server:

```bash
cd server
export TELEGRAM_BOT_TOKEN="123456789:your-bot-token"
export PUBLIC_SERVER_URL="http://localhost:8080"
export REDIS_ADDR="localhost:6379"
go run ./cmd/notifyme-server
```

## 3. Register Your Chat with `/start`

1. Open a direct message with your bot on Telegram (or add the bot to a Telegram group).
2. Send `/start` (or `/start@YourBotUsername` in a group).
3. The bot replies with:
   - Your `API_KEY` and `SERVER_ADDRESS` as shell `export` statements.
   - An attached `notifyme.conf` file ready to save directly to `~/.config/notifyme.conf`.
4. Save the file and tighten its permissions:

   ```bash
   mkdir -p ~/.config
   mv ~/Downloads/notifyme.conf ~/.config/notifyme.conf
   chmod 600 ~/.config/notifyme.conf
   ```

## 4. Install the Python CLI

`notifyme` requires Python 3.10+ and has no third-party runtime dependencies.

```bash
pip install ./cli
```

Or install in isolated mode with `pipx`:

```bash
pipx install ./cli
```

## 5. Send Your First Notification

```bash
notifyme -t "Hello from notifyme!"
```

You should receive the message immediately in your Telegram chat. Next, see [CLI Usage Guide](cli-usage.md) for image attachments, command wrapping, and shell workflows.
