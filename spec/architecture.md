# System Architecture Specification

## 1. Purpose

NotifyMe Bot enables command-line workflows to deliver asynchronous notifications (text, images, and wrapped command results) to Telegram private chats and groups over HTTP.

## 2. Components

### 2.1 Go Backend (`server/`)

A single binary (`notifyme-server`) runs two coordinated loops sharing a Redis store and a Telegram Bot API client:

1. **Telegram Bot Poller**: Long-polls Telegram `getUpdates`, handles registration and key lifecycle commands (`/start`, `/rotate`, `/revoke`, `/status`, `/help`), and delivers onboarding credentials and `notifyme.conf` files.
2. **HTTP Notification Server**: Exposes `POST /api/v1/notify` and `GET /healthz`. Authenticates requests by API key, deduplicates message UUIDs via Redis, and dispatches messages/photos/media groups to the mapped Telegram chat.

Graceful shutdown on `SIGINT` / `SIGTERM` stops accepting new HTTP connections, cancels the Telegram polling context, and drains in-flight requests up to a bounded shutdown timeout.

### 2.2 Redis Store

Redis is the sole external datastore, configured with AOF persistence (`appendonly yes`, `appendfsync everysec`) so API key registrations survive restarts.

#### Key Schema

All keys share a configurable prefix (default `notifyme:`):

- `notifyme:apikey:<sha256_hex>` (Hash, no TTL)
  - Fields:
    - `chat_id`: Signed 64-bit Telegram chat ID (positive for private chats, negative for groups/supergroups).
    - `chat_type`: Telegram chat type (`private`, `group`, `supergroup`).
    - `chat_title`: Group title or user display name.
    - `created_by`: Telegram user ID of the creator.
    - `created_at`: RFC 3339 UTC timestamp.
- `notifyme:chat:<chat_id>:apikey_hash` (String, no TTL)
  - Stores `<sha256_hex>` of the chat's active API key so `/rotate` and `/revoke` can atomically invalidate the previous key.
- `notifyme:dedup:<sha256_hex>:<uuid>` (String, TTL)
  - Scoped per API key hash to prevent cross-tenant UUID collisions or DoS.
  - Lifecycle:
    1. **Acquire**: `SET key "pending" NX EX 60` before calling Telegram. If `SET NX` returns false, the UUID has already been seen and the request is treated as a duplicate.
    2. **Commit**: After Telegram confirms delivery, `SET key "sent" EX <DEDUP_TTL>` (default `24h`).
    3. **Release on failure**: If Telegram delivery fails, `DEL key` so a subsequent client retry with the same UUID can succeed.

### 2.3 Python CLI (`cli/`)

A zero-dependency Python 3.10+ package exposing the `notifyme` console script. It reads `API_KEY` and `SERVER_ADDRESS` from `~/.config/notifyme.conf` and environment variables, generates a UUIDv4 per notification, supports text, image attachments, and subprocess wrapping (`notifyme -- <cmd>`), and retries transient failures with the same UUID.

## 3. Security Model

- **Key Generation**: 32 bytes from `crypto/rand`, encoded with unpadded base64url and prefixed with `nm_` (e.g., `nm_<43-char-token>`).
- **Hashed Storage**: Only the lowercase hex SHA-256 digest of an API key is persisted in Redis. Raw keys are displayed once during `/start` or `/rotate`.
- **Access Control**: Registration via `/start` is open by default. Operators can optionally restrict registration using `ALLOWED_USER_IDS` and/or `ALLOWED_CHAT_IDS`.
- **Transport Security**: Production deployments SHOULD terminate TLS at a reverse proxy (Caddy, Nginx, Traefik, Cloudflare Tunnel) in front of `notifyme-server` and set `PUBLIC_SERVER_URL` to an `https://` URL.
- **Upload Bounds**: HTTP request bodies are bounded by `MAX_UPLOAD_MB` (default `25`), with per-image size caps (`10 MB`, matching Telegram `sendPhoto` limits) and a maximum of `10` images per request (matching Telegram `sendMediaGroup` limits).

## 4. Failure Semantics

- **Network Timeout Between CLI and Server**: The CLI retries with exponential backoff using the same `message_id` UUID. If the first request succeeded on the server before the timeout, the server returns `200 OK` with `"status": "duplicate"` and does not re-send to Telegram.
- **Telegram Upstream Error**: The server releases the pending dedup lock and returns `502 Bad Gateway`, allowing the CLI to retry safely.
- **Redis Unavailable**: `GET /healthz` returns `503 Service Unavailable`; `POST /api/v1/notify` returns `503 Service Unavailable`.
