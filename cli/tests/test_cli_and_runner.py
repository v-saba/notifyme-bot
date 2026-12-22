"""Tests for notifyme.runner and notifyme.cli."""

from __future__ import annotations

import io
import sys
from pathlib import Path

from notifyme.cli import main, split_argv
from notifyme.client import NotifyResult
from notifyme.runner import BoundedOutputCapture, format_run_notification, run_command


def test_split_argv_preserves_wrapped_command_flags() -> None:
    cli_args, cmd_args = split_argv(["-t", "Backup", "--", "ls", "-la", "--color=never"])
    assert cli_args == ["-t", "Backup"]
    assert cmd_args == ["ls", "-la", "--color=never"]

    cli_only, none_cmd = split_argv(["-t", "Hello"])
    assert cli_only == ["-t", "Hello"]
    assert none_cmd is None


def test_bounded_output_capture_truncates_middle() -> None:
    cap = BoundedOutputCapture(max_chars=120)
    cap.append("START_" + ("A" * 300) + "_END")
    rendered, truncated = cap.render()
    assert truncated > 0
    assert rendered.startswith("START_")
    assert rendered.endswith("_END")
    assert "[truncated " in rendered
    assert len(rendered) <= 130  # small slack only if digit width changes


def test_run_command_preserves_exit_code_and_streams_output() -> None:
    out_buf = io.BytesIO()
    err_buf = io.BytesIO()
    res = run_command(
        [
            sys.executable,
            "-c",
            "import sys; print('hello out'); print('hello err', file=sys.stderr); sys.exit(7)",
        ],
        max_output=500,
        stdout_stream=out_buf,
        stderr_stream=err_buf,
    )
    assert res.returncode == 7
    assert b"hello out" in out_buf.getvalue()
    assert b"hello err" in err_buf.getvalue()
    assert "hello out" in res.output
    assert "hello err" in res.output

    formatted = format_run_notification(res, prefix_text="Build step")
    assert "Build step" in formatted
    assert "Command failed (exit 7" in formatted


def test_cli_default_message_and_command_wrapper_exit_code(tmp_path: Path, monkeypatch) -> None:
    conf = tmp_path / "notifyme.conf"
    conf.write_text("API_KEY=nm_abc\nSERVER_ADDRESS=http://localhost:8080\n", encoding="utf-8")

    sent_calls: list[dict[str, object]] = []

    def fake_send(cfg, text=None, image_paths=(), **kwargs):  # type: ignore[no-untyped-def]
        sent_calls.append({"cfg": cfg, "text": text, "images": list(image_paths)})
        return NotifyResult(status="sent", message_id="00000000-0000-4000-8000-000000000001")

    monkeypatch.setattr("notifyme.cli.send_notification", fake_send)

    # No-arg invocation sends default message and exits 0.
    rc = main(["--config", str(conf)])
    assert rc == 0
    assert len(sent_calls) == 1
    assert str(sent_calls[0]["text"]).startswith("Notification from ")

    # Command wrapper returns child exit code even when non-zero.
    rc_cmd = main(
        [
            "--config",
            str(conf),
            "-t",
            "Quick check",
            "--",
            sys.executable,
            "-c",
            "print('done'); raise SystemExit(42)",
        ]
    )
    assert rc_cmd == 42
    assert len(sent_calls) == 2
    assert "Quick check" in str(sent_calls[1]["text"])
    assert "exit 42" in str(sent_calls[1]["text"])
    assert "done" in str(sent_calls[1]["text"])
