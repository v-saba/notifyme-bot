# Deployment & Self-Hosting Guide

`notifyme-server` is a single static Go binary backed by Redis.

## Environment Variables

- `TELEGRAM_BOT_TOKEN` *(required)*: Telegram Bot API token issued by `@BotFather`.
- `PUBLIC_SERVER_URL` *(default: `http://localhost:8080`)*: Public base URL embedded in `/start` instructions and generated `notifyme.conf` files.
- `HTTP_LISTEN_ADDR` *(default: `:8080`)*: Local TCP listen address for the HTTP server.
- `REDIS_ADDR` *(default: `localhost:6379`)*: Redis `host:port`.
- `REDIS_PASSWORD` *(default: empty)*: Optional Redis password.
- `REDIS_DB` *(default: `0`)*: Redis database index.
- `REDIS_KEY_PREFIX` *(default: `notifyme:`)*: Key namespace prefix in Redis.
- `DEDUP_TTL` *(default: `24h`)*: Retention duration for deduplication UUID keys (Go duration syntax, e.g. `12h`, `24h`, `72h`).
- `MAX_UPLOAD_MB` *(default: `25`)*: Maximum HTTP request body size in MiB.
- `TELEGRAM_POLL_TIMEOUT` *(default: `30s`)*: Long-polling timeout for `getUpdates`.
- `ALLOWED_USER_IDS` *(default: empty)*: Optional comma-separated list of Telegram user IDs permitted to run `/start`, `/rotate`, and `/revoke`.
- `ALLOWED_CHAT_IDS` *(default: empty)*: Optional comma-separated list of Telegram chat IDs (including negative group IDs) permitted to run `/start`, `/rotate`, and `/revoke`.

## Redis Persistence

Because API key registrations live in Redis, **enable AOF persistence** so keys survive container or host restarts. The included [docker-compose.yml](../docker-compose.yml) configures:

```yaml
command: ["redis-server", "--appendonly", "yes", "--appendfsync", "everysec"]
```

Back up the `redis_data` volume (or `appendonlydir/`) according to your normal operational backup schedule. Only SHA-256 hashes of API keys are stored in Redis, never plaintext keys.

## TLS Termination (Reverse Proxy)

`notifyme-server` speaks plain HTTP on `HTTP_LISTEN_ADDR` so you can terminate TLS cleanly at your reverse proxy. Set `PUBLIC_SERVER_URL=https://notify.example.com`.

### Example: Caddy

```caddyfile
notify.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

### Example: Nginx

```nginx
server {
    listen 443 ssl http2;
    server_name notify.example.com;

    client_max_body_size 25M;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## Access Control Hardening

By default, anyone who discovers your Telegram bot can run `/start` to obtain an API key for their own chat. To restrict a private deployment to yourself or specific groups:

1. Run `/status` in your chat or group to see its exact `Chat ID`, or obtain your user ID.
2. Set `ALLOWED_USER_IDS` and/or `ALLOWED_CHAT_IDS` in `.env`:

   ```dotenv
   ALLOWED_USER_IDS=123456789
   ALLOWED_CHAT_IDS=-1009876543210
   ```

3. Restart `notifyme-server`. Existing registered API keys continue working until revoked with `/revoke` or rotated with `/rotate`.

## Health Check & Graceful Shutdown

- Probe `GET /healthz` for liveness and Redis readiness (`200 OK` when healthy, `503 Service Unavailable` when Redis is unreachable).
- `notifyme-server` traps `SIGINT` and `SIGTERM`, stops accepting new HTTP requests, cancels the Telegram polling loop, and drains in-flight requests cleanly before exiting.
