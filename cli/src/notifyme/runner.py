"""Subprocess wrapper that streams live output while capturing a bounded summary."""

from __future__ import annotations

import shlex
import signal
import subprocess
import sys
import threading
import time
from dataclasses import dataclass
from typing import BinaryIO, Sequence


@dataclass(frozen=True)
class RunResult:
    command: list[str]
    returncode: int
    duration_seconds: float
    output: str
    truncated_chars: int


class BoundedOutputCapture:
    """Thread-safe output accumulator that preserves head and tail within bounded memory."""

    def __init__(self, max_chars: int) -> None:
        self.max_chars = max(0, max_chars)
        self._lock = threading.Lock()
        self._head_limit = max(1, (self.max_chars * 2) // 5) if self.max_chars > 0 else 0
        self._tail_limit = max(1, self.max_chars - self._head_limit) if self.max_chars > 0 else 0
        self._head_parts: list[str] = []
        self._head_len = 0
        self._tail = ""
        self._total_chars = 0

    def append(self, text: str) -> None:
        if not text:
            return
        with self._lock:
            self._total_chars += len(text)
            if self.max_chars == 0:
                return

            remaining_head = self._head_limit - self._head_len
            if remaining_head > 0:
                take = text[:remaining_head]
                self._head_parts.append(take)
                self._head_len += len(take)
                rest = text[remaining_head:]
            else:
                rest = text

            if rest:
                combined = self._tail + rest
                if len(combined) > self._tail_limit:
                    self._tail = combined[-self._tail_limit :]
                else:
                    self._tail = combined

    def render(self) -> tuple[str, int]:
        """Return (output_text, truncated_char_count)."""
        with self._lock:
            if self.max_chars == 0:
                return "", self._total_chars

            head = "".join(self._head_parts)
            if self._total_chars <= self.max_chars:
                return head + self._tail, 0

            # Reserve space for the truncation marker inside max_chars when feasible.
            omitted = max(1, self._total_chars - len(head) - len(self._tail))
            marker = f"\n... [truncated {omitted} chars] ...\n"
            if len(marker) >= self.max_chars:
                return (head + self._tail)[: self.max_chars], self._total_chars - self.max_chars

            budget = self.max_chars - len(marker)
            head_keep = min(len(head), (budget * 2) // 5)
            tail_keep = min(len(self._tail), budget - head_keep)
            # Recompute exact omitted character count after trimming for marker space.
            exact_omitted = max(1, self._total_chars - head_keep - tail_keep)
            marker = f"\n... [truncated {exact_omitted} chars] ...\n"
            rendered = head[:head_keep] + marker + (self._tail[-tail_keep:] if tail_keep > 0 else "")
            return rendered, exact_omitted


def run_command(
    command: Sequence[str],
    max_output: int = 2500,
    stdout_stream: BinaryIO | None = None,
    stderr_stream: BinaryIO | None = None,
) -> RunResult:
    """Execute a command, teeing stdout/stderr live while capturing bounded output."""
    if not command:
        raise ValueError("command must not be empty")

    out_target = stdout_stream if stdout_stream is not None else sys.stdout.buffer
    err_target = stderr_stream if stderr_stream is not None else sys.stderr.buffer

    capture = BoundedOutputCapture(max_output)
    start = time.monotonic()

    try:
        proc = subprocess.Popen(
            list(command),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
    except FileNotFoundError:
        duration = time.monotonic() - start
        msg = f"Command not found: {command[0]}"
        err_target.write((msg + "\n").encode("utf-8"))
        err_target.flush()
        return RunResult(
            command=list(command),
            returncode=127,
            duration_seconds=duration,
            output=msg,
            truncated_chars=0,
        )
    except PermissionError:
        duration = time.monotonic() - start
        msg = f"Permission denied executing: {command[0]}"
        err_target.write((msg + "\n").encode("utf-8"))
        err_target.flush()
        return RunResult(
            command=list(command),
            returncode=126,
            duration_seconds=duration,
            output=msg,
            truncated_chars=0,
        )

    def _pump(pipe: BinaryIO | None, sink: BinaryIO) -> None:
        if pipe is None:
            return
        try:
            while True:
                chunk = pipe.read(4096)
                if not chunk:
                    break
                try:
                    sink.write(chunk)
                    sink.flush()
                except OSError:
                    pass
                capture.append(chunk.decode("utf-8", errors="replace"))
        finally:
            pipe.close()

    t_out = threading.Thread(target=_pump, args=(proc.stdout, out_target), daemon=True)
    t_err = threading.Thread(target=_pump, args=(proc.stderr, err_target), daemon=True)
    t_out.start()
    t_err.start()

    in_main_thread = threading.current_thread() is threading.main_thread()
    prev_sigint = None
    if in_main_thread:
        def _forward_sigint(signum: int, _frame: object) -> None:
            if proc.poll() is None:
                try:
                    proc.send_signal(signum)
                except OSError:
                    pass

        prev_sigint = signal.signal(signal.SIGINT, _forward_sigint)

    try:
        raw_rc = proc.wait()
    finally:
        if in_main_thread and prev_sigint is not None:
            signal.signal(signal.SIGINT, prev_sigint)
        t_out.join()
        t_err.join()

    duration = time.monotonic() - start
    returncode = 128 + (-raw_rc) if raw_rc < 0 else raw_rc
    output, truncated = capture.render()

    return RunResult(
        command=list(command),
        returncode=returncode,
        duration_seconds=duration,
        output=output,
        truncated_chars=truncated,
    )


def format_duration(seconds: float) -> str:
    if seconds < 60:
        return f"{seconds:.1f}s"
    total_sec = int(seconds)
    mins, secs = divmod(total_sec, 60)
    hours, mins = divmod(mins, 60)
    if hours > 0:
        return f"{hours}h {mins}m {secs}s"
    return f"{mins}m {secs}s"


def format_run_notification(result: RunResult, prefix_text: str | None = None) -> str:
    """Format a command execution result into a readable Telegram notification."""
    status = "succeeded" if result.returncode == 0 else "failed"
    cmd_str = shlex.join(result.command)
    lines: list[str] = []
    if prefix_text and prefix_text.strip():
        lines.append(prefix_text.strip())
    lines.append(f"Command {status} (exit {result.returncode}, {format_duration(result.duration_seconds)}):")
    lines.append(f"$ {cmd_str}")
    output = result.output.strip()
    if output:
        lines.append("")
        lines.append(output)
    return "\n".join(lines)
