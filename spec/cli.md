# Python CLI Specification (`notifyme`)

## 1. Overview

`notifyme` is a zero-dependency Python 3.10+ command-line tool that sends notifications to a `notifyme-server` instance.

## 2. Configuration

### 2.1 Config File (`~/.config/notifyme.conf`)

Default path: `~/.config/notifyme.conf`, overridable via `--config <PATH>` or the `NOTIFYME_CONFIG` environment variable.

Format: Simple line-oriented `KEY=VALUE` pairs compatible with shell sourcing:

- Blank lines and lines starting with `#` are ignored.
- Optional leading `export ` keyword is stripped.
- Optional matching single (`'...'`) or double (`"..."`) quotes around values are stripped.
- Supported keys:
  - `API_KEY`: Bearer token issued by the bot.
  - `SERVER_ADDRESS`: Base URL of the server (e.g., `https://notify.example.com` or `http://localhost:8080`). Trailing `/` is normalized away.

### 2.2 Precedence

1. Environment variables (`API_KEY`, `SERVER_ADDRESS`) take highest precedence.
2. Values from the config file are used when the corresponding environment variable is unset or empty.
3. If either `API_KEY` or `SERVER_ADDRESS` is still missing, `notifyme` prints an actionable error message to `stderr` and exits with status `2` (or, in command-wrapper mode, runs/reports appropriately — configuration is validated before running or warns clearly; specifically, `notifyme` validates configuration upfront before sending or running so misconfiguration is caught immediately unless noted otherwise).

*Note*: In command-wrapper mode (`notifyme -- <cmd>`), configuration is validated before launching `<cmd>` so the user does not wait hours for a long job only to discover a missing config file.

## 3. Command-Line Interface

```text
notifyme [OPTIONS] [-- COMMAND [ARGS...]]
```

### 3.1 Arguments & Options

- `-t TEXT`, `--text TEXT`: Notification message text.
- `-i PATH`, `--image PATH`: Path to an image file to attach. May be repeated up to 10 times. Validated for existence and readability before sending.
- `-c PATH`, `--config PATH`: Path to config file (default `~/.config/notifyme.conf` or `$NOTIFYME_CONFIG`).
- `--timeout SECONDS`: Per-request HTTP timeout in seconds (default `30.0`).
- `--retries N`: Maximum retry attempts on transient network or 5xx errors (default `3`).
- `--max-output CHARS`: Maximum captured command output length in characters before truncation (default `2500`).
- `--version`: Print CLI version and exit `0`.
- `-- COMMAND [ARGS...]`: Everything after `--` is executed as a child command without flag parsing by `notifyme`.

### 3.2 Invocation Modes

1. **Default Mode** (no `-t`, no `-i`, no `-- COMMAND`):
   - Sends a default notification message: `Notification from <hostname> (<cwd>)`.
2. **Text / Image Mode** (`-t` and/or `-i`, no `-- COMMAND`):
   - Sends the specified text and/or image attachment(s).
3. **Command Wrapper Mode** (`-- COMMAND [ARGS...]`):
   - Executes `COMMAND [ARGS...]` directly (no shell interpolation, preserving exact argv).
   - Streams `stdout` and `stderr` live to the local terminal (`sys.stdout` / `sys.stderr`) while capturing combined output into a bounded buffer.
   - Forwards `SIGINT` to the child process.
   - Truncates captured output if it exceeds `--max-output` characters by preserving the beginning and end of the output separated by `\n... [truncated N chars] ...\n`.
   - Formats the notification message with:
     - Optional `-t` prefix (if provided)
     - Command line, status (`succeeded` / `failed`), exit code, and elapsed duration
     - Captured (and possibly truncated) output snippet
   - Attaches any `-i` images if also specified.
   - Exits with the **exact exit code** of the wrapped command (if terminated by signal `S`, exits with `128 + S`). If sending the notification fails after retries, prints an error to `stderr` while still preserving the wrapped command's exit code.

## 4. Transport, Retries, and Deduplication

- Endpoint: `POST <SERVER_ADDRESS>/api/v1/notify`
- Auth header: `Authorization: Bearer <API_KEY>`
- Deduplication header: `X-Message-ID: <uuid4>` (also included as `message_id` in JSON / multipart payload).
- Uses `application/json` when no images are attached, and `multipart/form-data` when one or more `-i` images are provided.
- Retries up to `--retries` times with exponential backoff (`0.5s`, `1.0s`, `2.0s`, ...) on connection errors, timeouts, and HTTP `5xx` / `429` responses, always reusing the **same UUIDv4**.
- Non-retryable `4xx` responses (`400`, `401`, `413`, `415`) fail immediately without retry.
- In standalone mode (no wrapped command), exits `0` on `sent` or `duplicate`, and `1` on delivery failure.
