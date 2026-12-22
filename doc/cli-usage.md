# CLI Usage Guide

`notifyme` is designed to drop cleanly into everyday terminal workflows, shell pipelines, and CI/batch scripts.

## Configuration

By default, `notifyme` reads `~/.config/notifyme.conf`:

```ini
# NotifyMe configuration (~/.config/notifyme.conf)
API_KEY=nm_...
SERVER_ADDRESS=https://notify.example.com
```

You can also override either value with environment variables (which take precedence over the config file) or pass a custom file path:

```bash
export API_KEY="nm_..."
export SERVER_ADDRESS="https://notify.example.com"

# Or specify an alternate config file (e.g., for a team Telegram group)
notifyme --config ~/.config/notifyme-team.conf -t "Deployment succeeded"
```

## Common Workflows

### 1. Notify After a Long Operation

```bash
cmake --build .. && notifyme -t "Build complete"
```

To get notified on either success or failure:

```bash
cmake --build .. && notifyme -t "Build succeeded" || notifyme -t "Build FAILED"
```

### 2. Default Notification (No Arguments)

Running `notifyme` with no flags sends a short default notification containing your hostname and current working directory:

```bash
make all && notifyme
# Sends: Notification from workstation-01 (/home/user/project)
```

### 3. Attach Images (`-i` / `--image`)

Attach a single image or repeat `-i` up to 10 times (each image must be `<= 10 MiB`):

```bash
notifyme -t "Training finished" -i loss_curve.png
notifyme -t "Nightly benchmarks" -i cpu.png -i memory.png -i latency.png
```

You can also send images without `-t`:

```bash
notifyme -i screenshot.png
```

### 4. Wrap a Command (`notifyme -- <COMMAND>`)

Run any command under `notifyme` to stream its output live to your terminal while forwarding its exit status, elapsed duration, and truncated output to Telegram when it completes:

```bash
notifyme -- dd if=/dev/sda of=/dev/null
```

Add an optional `-t` label or adjust the captured output limit (`--max-output`, default 2500 characters):

```bash
notifyme -t "Disk benchmark" --max-output 1500 -- dd if=/dev/zero of=/dev/null bs=1M count=1024
```

Key guarantees in command-wrapper mode:

- Flags after `--` are passed untouched to the wrapped command (`notifyme -- ls -la --color=never`).
- `stdout` and `stderr` stream live to your terminal while a bounded head+tail buffer captures output without unbounded memory growth.
- `notifyme` exits with the **exact exit code** of the wrapped command so downstream shell logic (`&&`, `||`, CI checks) continues to work identically.
- `SIGINT` (Ctrl+C) is forwarded to the wrapped process.

### 5. Retries and Deduplication

Every `notifyme` invocation attaches a freshly generated UUIDv4 (`X-Message-ID`). If a transient network error or HTTP `5xx` occurs, `notifyme` retries with exponential backoff using the **same UUID**. If the server already delivered the notification on an earlier attempt, it drops the duplicate and returns `200 OK` (`duplicate`).

```bash
notifyme --timeout 15 --retries 5 -t "Important alert"
```
