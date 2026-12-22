"""Tests for notifyme.client (JSON, multipart, UUID retry deduplication)."""

from __future__ import annotations

import io
import json
import urllib.error
import urllib.request
from pathlib import Path

import pytest

from notifyme.client import NotifyError, build_multipart_body, send_notification
from notifyme.config import Config


class _FakeResponse:
    def __init__(self, payload: dict[str, str]) -> None:
        self._raw = json.dumps(payload).encode("utf-8")

    def read(self) -> bytes:
        return self._raw

    def __enter__(self) -> _FakeResponse:
        return self

    def __exit__(self, *args: object) -> None:
        return None


def test_send_json_and_retry_reuses_same_uuid() -> None:
    cfg = Config(api_key="nm_test", server_address="https://notify.example.com")
    seen_uuids: list[str] = []
    sleeps: list[float] = []
    attempts = 0

    def fake_opener(req: urllib.request.Request, timeout: float = 30.0) -> _FakeResponse:
        nonlocal attempts
        attempts += 1
        assert req.get_header("Authorization") == "Bearer nm_test"
        assert req.get_header("Content-type") == "application/json"
        msg_id = req.get_header("X-message-id")
        assert msg_id is not None
        seen_uuids.append(msg_id)
        body = json.loads(req.data.decode("utf-8"))  # type: ignore[union-attr]
        assert body["message_id"] == msg_id
        assert body["text"] == "Build finished"

        if attempts == 1:
            raise urllib.error.URLError("connection reset")
        if attempts == 2:
            raise urllib.error.HTTPError(
                req.full_url,
                502,
                "Bad Gateway",
                hdrs={},  # type: ignore[arg-type]
                fp=io.BytesIO(b'{"error":"telegram timeout"}'),
            )
        return _FakeResponse({"status": "duplicate", "message_id": msg_id})

    res = send_notification(
        cfg,
        text="Build finished",
        retries=3,
        backoff_base=0.25,
        sleep_fn=sleeps.append,
        opener=fake_opener,
    )
    assert res.status == "duplicate"
    assert len(seen_uuids) == 3
    assert len(set(seen_uuids)) == 1
    assert res.message_id == seen_uuids[0]
    assert sleeps == [0.25, 0.5]


def test_non_retryable_4xx_fails_immediately() -> None:
    cfg = Config(api_key="nm_bad", server_address="https://notify.example.com")
    calls = 0

    def fake_opener(req: urllib.request.Request, timeout: float = 30.0) -> _FakeResponse:
        nonlocal calls
        calls += 1
        raise urllib.error.HTTPError(
            req.full_url,
            401,
            "Unauthorized",
            hdrs={},  # type: ignore[arg-type]
            fp=io.BytesIO(b'{"error":"invalid API key"}'),
        )

    with pytest.raises(NotifyError, match="HTTP 401.*invalid API key"):
        send_notification(cfg, text="Hi", retries=3, sleep_fn=lambda _: None, opener=fake_opener)
    assert calls == 1


def test_send_multipart_with_images(tmp_path: Path) -> None:
    img1 = tmp_path / "plot1.png"
    img2 = tmp_path / "plot2.jpg"
    img1.write_bytes(b"\x89PNG\r\n\x1a\ndata1")
    img2.write_bytes(b"\xff\xd8\xffdata2")

    cfg = Config(api_key="nm_test", server_address="http://localhost:8080")
    captured: dict[str, object] = {}

    def fake_opener(req: urllib.request.Request, timeout: float = 30.0) -> _FakeResponse:
        captured["content_type"] = req.get_header("Content-type")
        captured["data"] = req.data
        captured["msg_id"] = req.get_header("X-message-id")
        return _FakeResponse({"status": "sent", "message_id": str(captured["msg_id"])})

    res = send_notification(
        cfg,
        text="Charts attached",
        image_paths=[img1, img2],
        opener=fake_opener,
    )
    assert res.status == "sent"
    assert str(captured["content_type"]).startswith("multipart/form-data; boundary=")
    raw_body = captured["data"]
    assert isinstance(raw_body, bytes)
    assert b'name="text"' in raw_body
    assert b"Charts attached" in raw_body
    assert b'filename="plot1.png"' in raw_body
    assert b'filename="plot2.jpg"' in raw_body
    assert b"\x89PNG\r\n\x1a\ndata1" in raw_body


def test_build_multipart_sanitizes_filename() -> None:
    body, ctype = build_multipart_body(
        {"text": "hi"},
        [("image", 'bad"\r\nname.png', b"123", "image/png")],
        boundary="testbnd",
    )
    assert ctype == "multipart/form-data; boundary=testbnd"
    assert b'filename="badname.png"' in body
