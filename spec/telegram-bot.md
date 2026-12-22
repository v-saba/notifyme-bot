# Telegram Bot Specification

## 1. Update Transport

The backend uses Telegram Bot API long polling (`getUpdates`) with an explicit timeout (default 30s) and tracks `offset = last_update_id + 1`. At startup, the server calls `getMe` to learn its bot username so group commands addressed as `/command@BotUsername` are matched accurately.

## 2. Chat Types

The bot supports:

- **Private chats (`private`)**: Direct messages with a single Telegram user.
- **Group and supergroup chats (`group`, `supergroup`)**: Shared channels where any authorized member can trigger notifications to the group using the group's API key.

## 3. Access Control (Allowlist)

Registration commands (`/start`, `/rotate`) check optional allowlists configured via environment variables:

- `ALLOWED_USER_IDS`: Comma-separated list of integer Telegram user IDs.
- `ALLOWED_CHAT_IDS`: Comma-separated list of integer Telegram chat IDs.

Authorization logic:

- If **both** lists are empty/unset, registration is **open** to any user or group chat.
- If **either** list is configured, a request is permitted if the invoking user's ID is in `ALLOWED_USER_IDS` **or** the current chat's ID is in `ALLOWED_CHAT_IDS`.
- Unauthorized `/start` or `/rotate` attempts receive a polite rejection message and do not mutate Redis.

## 4. Commands

Command matching is case-insensitive on the command token and strips an optional `@<BotUsername>` suffix. Commands addressed to a different `@OtherBot` are ignored.

### `/start`

Initiates onboarding for the current chat:

1. Checks allowlist authorization.
2. Checks Redis (`notifyme:chat:<chat_id>:apikey_hash`) for an existing active key.
3. **If no key exists**:
   - Generates a new API key (`nm_<base64url(32 bytes)>`).
   - Persists its SHA-256 hash and chat metadata in Redis.
   - Replies with a message containing:
     - `SERVER_ADDRESS` (`PUBLIC_SERVER_URL`) and `API_KEY`.
     - Shell `export` commands for environment-variable usage.
     - Instructions to save the attached `notifyme.conf` to `~/.config/notifyme.conf` with `chmod 600`.
     - In group chats, a short notice that the key is visible to group members and can be changed anytime with `/rotate` or disabled with `/revoke`.
   - Sends a downloadable file named `notifyme.conf` via `sendDocument` with content:

     ```ini
     # NotifyMe configuration (~/.config/notifyme.conf)
     API_KEY=nm_...
     SERVER_ADDRESS=https://notify.example.com
     ```

4. **If a key already exists**:
   - Does not expose the old key (which is stored hashed only).
   - Replies with the chat ID, `SERVER_ADDRESS`, and instructions to use `/rotate` to issue a new key or `/revoke` to disable notifications.

### `/rotate`

1. Checks allowlist authorization.
2. Generates a new API key, deletes the previous key hash from Redis (if present), and stores the new hash and metadata.
3. Replies with the new credentials and sends an updated `notifyme.conf` document.

### `/revoke`

1. Checks allowlist authorization.
2. Removes the active key hash and chat pointer from Redis (if present).
3. Confirms revocation (or reports that no active key was configured).

### `/status`

Reports whether this chat currently has an active API key, the chat ID, chat type, and the configured `SERVER_ADDRESS`.

### `/help`

Displays the list of bot commands and concise `notifyme` CLI usage examples.
