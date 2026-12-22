# HTTP API Specification

Base path: `/api/v1` (plus `/healthz` at root).

## 1. Health Check

### `GET /healthz`

Verifies server liveness and Redis connectivity (`PING`).

- **Success (`200 OK`)**:

  ```json
  {
    "status": "ok",
    "redis": "ok"
  }
  ```

- **Failure (`503 Service Unavailable`)**:

  ```json
  {
    "status": "degraded",
    "redis": "unreachable"
  }
  ```

## 2. Send Notification

### `POST /api/v1/notify`

Sends a text message, image(s), or both to the Telegram chat associated with the authenticated API key.

#### 2.1 Authentication

Requests MUST include an HTTP `Authorization` header:

```http
Authorization: Bearer <API_KEY>
```

Missing, malformed, or unknown API keys return `401 Unauthorized`.

#### 2.2 Deduplication Metadata (`message_id`)

Clients SHOULD provide a UUIDv4 identifier so retries do not produce duplicate Telegram messages:

- HTTP header: `X-Message-ID: <uuid>`
- JSON body field: `"message_id": "<uuid>"`
- Multipart form field: `message_id`

Rules:

- If both header and body/form specify a `message_id`, they MUST be equal (case-insensitive); otherwise the server returns `400 Bad Request`.
- If supplied, `message_id` MUST be a valid canonical UUID (`8-4-4-4-12` hex format); otherwise the server returns `400 Bad Request`.
- If omitted, the server generates a server-side UUIDv4 for response tracking (no retry deduplication occurs for omitted IDs).
- Deduplication is scoped per API key hash. When a previously seen `message_id` is received within `DEDUP_TTL`, the server drops the delivery and returns `200 OK` with `"status": "duplicate"`.

#### 2.3 Request Formats

##### Option A: `application/json`

```json
{
  "text": "Build complete on host-01",
  "message_id": "550e8400-e29b-41d4-a716-446655440000"
}
```

- `text` (string, required when no images are attached): UTF-8 notification text.
- `message_id` (string, optional): Canonical UUID.

##### Option B: `multipart/form-data`

- `text` (form field, optional if at least one `image` is provided): UTF-8 notification text.
- `message_id` (form field, optional): Canonical UUID.
- `image` (repeatable file part, 0 to 10 parts): Image binary payload. Each image MUST be `<= 10 MiB`. Total request size MUST be `<= MAX_UPLOAD_MB` (default `25 MiB`).

At least one of non-empty `text` or one `image` MUST be present; otherwise the server returns `400 Bad Request`.

#### 2.4 Telegram Delivery Mapping

- **0 images**: Calls `sendMessage`. Messages exceeding Telegram's 4096-character limit are split cleanly into sequential chunks.
- **1 image**: Calls `sendPhoto`. If `text` fits within Telegram's 1024-character caption limit, it is sent as the photo caption. If `text` exceeds 1024 characters, the photo is sent without a truncated caption and `text` is delivered immediately after via `sendMessage` (chunked if > 4096 chars).
- **2 to 10 images**: Calls `sendMediaGroup`. If `text` fits within 1024 characters, it is attached as the caption on the first media item. If `text` exceeds 1024 characters, it is delivered immediately after via `sendMessage`.

#### 2.5 Responses

- `200 OK` (delivered):

  ```json
  {
    "status": "sent",
    "message_id": "550e8400-e29b-41d4-a716-446655440000"
  }
  ```

- `200 OK` (duplicate dropped):

  ```json
  {
    "status": "duplicate",
    "message_id": "550e8400-e29b-41d4-a716-446655440000"
  }
  ```

- Error responses always use JSON `{"error": "<message>"}`:
  - `400 Bad Request`: Invalid JSON/multipart payload, empty notification, invalid UUID, or > 10 images.
  - `401 Unauthorized`: Missing or unrecognized API key.
  - `413 Request Entity Too Large`: Body exceeds `MAX_UPLOAD_MB` or an individual image exceeds 10 MiB.
  - `415 Unsupported Media Type`: `Content-Type` is neither `application/json` nor `multipart/form-data`.
  - `502 Bad Gateway`: Telegram Bot API returned an error or timed out (dedup lock released).
  - `503 Service Unavailable`: Redis error.
