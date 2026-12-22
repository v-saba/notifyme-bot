"""HTTP client with multipart image uploads and UUID retry deduplication."""

from __future__ import annotations

import json
import mimetypes
import time
import urllib.error
import urllib.request
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import Callable, Sequence

from notifyme.config import Config

MAX_IMAGES = 10
MAX_SINGLE_IMAGE_BYTES = 10 * 1024 * 1024  # 10 MiB


class NotifyError(Exception):
    """Raised when sending a notification fails."""


@dataclass(frozen=True)
class NotifyResult:
    status: str
    message_id: str


def validate_images(image_paths: Sequence[Path]) -> list[tuple[str, bytes, str]]:
    """Validate and read image attachments prior to sending."""
    if len(image_paths) > MAX_IMAGES:
        raise NotifyError(f"Too many images ({len(image_paths)}): at most {MAX_IMAGES} allowed.")

    loaded: list[tuple[str, bytes, str]] = []
    for path in image_paths:
        expanded = path.expanduser()
        if not expanded.exists():
            raise NotifyError(f"Image file not found: {path}")
        if not expanded.is_file():
            raise NotifyError(f"Image path is not a regular file: {path}")
        size = expanded.stat().st_size
        if size == 0:
            raise NotifyError(f"Image file is empty: {path}")
        if size > MAX_SINGLE_IMAGE_BYTES:
            raise NotifyError(f"Image file {path} exceeds 10 MiB limit ({size} bytes).")
        try:
            data = expanded.read_bytes()
        except OSError as exc:
            raise NotifyError(f"Failed to read image {path}: {exc}") from exc
        content_type, _ = mimetypes.guess_type(expanded.name)
        loaded.append((expanded.name, data, content_type or "application/octet-stream"))
    return loaded


def build_multipart_body(
    fields: dict[str, str],
    files: Sequence[tuple[str, str, bytes, str]],
    boundary: str | None = None,
) -> tuple[bytes, str]:
    """Encode fields and binary files as RFC 7578 multipart/form-data.

    Each item in `files` is `(field_name, filename, data, content_type)`.
    """
    bnd = boundary or f"notifyme-{uuid.uuid4().hex}"
    parts: list[bytes] = []

    for name, value in fields.items():
        parts.append(
            f"--{bnd}\r\n"
            f'Content-Disposition: form-data; name="{name}"\r\n\r\n'
            f"{value}\r\n".encode("utf-8")
        )

    for field_name, filename, data, content_type in files:
        safe_name = filename.replace('"', "").replace("\r", "").replace("\n", "")
        header = (
            f"--{bnd}\r\n"
            f'Content-Disposition: form-data; name="{field_name}"; filename="{safe_name}"\r\n'
            f"Content-Type: {content_type}\r\n\r\n"
        ).encode("utf-8")
        parts.append(header + data + b"\r\n")

    parts.append(f"--{bnd}--\r\n".encode("utf-8"))
    return b"".join(parts), f"multipart/form-data; boundary={bnd}"


def send_notification(
    config: Config,
    text: str | None = None,
    image_paths: Sequence[Path] = (),
    message_id: str | None = None,
    timeout: float = 30.0,
    retries: int = 3,
    backoff_base: float = 0.5,
    sleep_fn: Callable[[float], None] = time.sleep,
    opener: Callable[..., object] = urllib.request.urlopen,
) -> NotifyResult:
    """Send a notification with UUIDv4 metadata and retry on transient failures."""
    images = validate_images(image_paths)
    if (text is None or not text.strip()) and not images:
        raise NotifyError("Notification must include non-empty text or at least one image.")

    msg_id = message_id or str(uuid.uuid4())
    url = f"{config.server_address}/api/v1/notify"

    headers = {
        "Authorization": f"Bearer {config.api_key}",
        "X-Message-ID": msg_id,
        "User-Agent": "notifyme-cli/0.1.0",
    }

    if images:
        fields: dict[str, str] = {"message_id": msg_id}
        if text:
            fields["text"] = text
        file_parts = [("image", name, data, ctype) for name, data, ctype in images]
        body, content_type = build_multipart_body(fields, file_parts)
    else:
        payload = {"text": text or "", "message_id": msg_id}
        body = json.dumps(payload).encode("utf-8")
        content_type = "application/json"

    headers["Content-Type"] = content_type
    request = urllib.request.Request(url, data=body, headers=headers, method="POST")

    last_error: Exception | None = None
    for attempt in range(retries + 1):
        try:
            with opener(request, timeout=timeout) as resp:  # type: ignore[operator]
                raw = resp.read().decode("utf-8", errors="replace")
            try:
                parsed = json.loads(raw) if raw else {}
            except json.JSONDecodeError:
                parsed = {}
            return NotifyResult(
                status=str(parsed.get("status", "sent")),
                message_id=str(parsed.get("message_id", msg_id)),
            )
        except urllib.error.HTTPError as exc:
            err_body = ""
            try:
                err_body = exc.read().decode("utf-8", errors="replace")
            except Exception:
                pass
            detail = _extract_error_detail(err_body) or exc.reason
            if 400 <= exc.code < 500 and exc.code != 429:
                raise NotifyError(f"Server rejected request (HTTP {exc.code}): {detail}") from exc
            last_error = NotifyError(f"Server error (HTTP {exc.code}): {detail}")
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            last_error = NotifyError(f"Network error contacting {url}: {exc}")

        if attempt < retries:
            sleep_fn(backoff_base * (2**attempt))

    assert last_error is not None
    raise last_error


def _extract_error_detail(body: str) -> str:
    if not body:
        return ""
    try:
        data = json.loads(body)
        if isinstance(data, dict) and "error" in data:
            return str(data["error"])
    except json.JSONDecodeError:
        pass
    return body.strip()[:200]
