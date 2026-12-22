# NotifyMe Bot

Send Telegram notifications from your terminal when long-running builds, scripts, or batch jobs finish.

NotifyMe Bot consists of two components:

1. **Go Backend (`server/`)**: A self-hosted Telegram bot and HTTP notification server backed by Redis. Users (or Telegram groups) run `/start` to receive an API key, server address, and a ready-to-save `notifyme.conf`.
2. **Python CLI (`cli/`)**: A zero-dependency `notifyme` CLI that sends text messages, attaches images, wraps arbitrary commands (`notifyme -- <cmd>`), and retries safely with UUID deduplication.

## Quick Example

```bash
# Notify after a build finishes
cmake --build .. && notifyme -t "Build complete"

# Attach one or more images
notifyme -t "Training loss curve" -i loss.png -i accuracy.png

# Run a command and forward its exit code + truncated output
notifyme -- dd if=/dev/zero of=/dev/null bs=1M count=512

# Send a default notification with no arguments
notifyme
```

## Architecture

```mermaid
flowchart LR
    CLI["Python CLI (notifyme)"] -->|"POST /api/v1/notify + Bearer key + UUID"| HTTP["Go HTTP Server"]
    HTTP -->|"Verify key hash & dedup UUID"| Redis["Redis (AOF + TTL)"]
    HTTP -->|"sendMessage / sendPhoto / sendMediaGroup"| TG["Telegram Bot API"]
    TG -->|"Long polling getUpdates"| Bot["Go Bot Handler"]
    Bot -->|"Store / rotate / revoke key hash"| Redis
    Bot -->|"/start instructions + notifyme.conf"| TG
```

## Quickstart

1. Create a Telegram bot with [@BotFather](https://t.me/BotFather) and obtain `TELEGRAM_BOT_TOKEN`.
2. Start Redis and `notifyme-server` with Docker Compose:

   ```bash
   export TELEGRAM_BOT_TOKEN="123456:your-bot-token"
   export PUBLIC_SERVER_URL="http://localhost:8080"
   docker compose up --build -d
   ```

3. Message your bot `/start` on Telegram (or add it to a group and run `/start`). Save the attached `notifyme.conf` to `~/.config/notifyme.conf` (with `chmod 600 ~/.config/notifyme.conf`).
4. Install the Python CLI:

   ```bash
   pip install ./cli
   notifyme -t "Hello from notifyme!"
   ```

## Documentation & Specifications

- User Documentation (`doc/`):
  - [Getting Started](doc/getting-started.md)
  - [CLI Usage Guide](doc/cli-usage.md)
  - [Deployment & Self-Hosting](doc/deployment.md)
- Engineering Specifications (`spec/`):
  - [System Architecture](spec/architecture.md)
  - [HTTP API Specification](spec/http-api.md)
  - [Telegram Bot Specification](spec/telegram-bot.md)
  - [CLI Specification](spec/cli.md)

## License

Licensed under the [MIT License](LICENSE).
