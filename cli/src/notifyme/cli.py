"""Command-line entrypoint for notifyme."""

from __future__ import annotations

import argparse
import os
import socket
import sys
from pathlib import Path
from typing import Sequence

from notifyme import __version__
from notifyme.client import MAX_IMAGES, NotifyError, send_notification, validate_images
from notifyme.config import ConfigError, load_config
from notifyme.runner import format_run_notification, run_command


def split_argv(argv: Sequence[str]) -> tuple[list[str], list[str] | None]:
    """Split CLI arguments on the first `--` delimiter.

    Returns `(cli_args, command_args)` where `command_args` is `None` when `--` is absent.
    """
    args_list = list(argv)
    if "--" in args_list:
        idx = args_list.index("--")
        return args_list[:idx], args_list[idx + 1 :]
    return args_list, None


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="notifyme",
        description="Send Telegram notifications from the terminal via notifyme-server.",
        epilog="Use `-- COMMAND [ARGS...]` to run a command and forward its output and exit code.",
    )
    parser.add_argument(
        "-t",
        "--text",
        default=None,
        help="Notification message text (or label prefix when wrapping a command).",
    )
    parser.add_argument(
        "-i",
        "--image",
        action="append",
        default=[],
        metavar="PATH",
        help=f"Attach an image file (repeatable, up to {MAX_IMAGES} images).",
    )
    parser.add_argument(
        "-c",
        "--config",
        default=None,
        metavar="PATH",
        help="Path to config file (default: ~/.config/notifyme.conf or $NOTIFYME_CONFIG).",
    )
    parser.add_argument(
        "--timeout",
        type=float,
        default=30.0,
        help="Per-request HTTP timeout in seconds (default: 30.0).",
    )
    parser.add_argument(
        "--retries",
        type=int,
        default=3,
        help="Retry attempts on transient network or 5xx errors (default: 3).",
    )
    parser.add_argument(
        "--max-output",
        type=int,
        default=2500,
        help="Maximum command output length in characters before truncation (default: 2500).",
    )
    parser.add_argument(
        "--version",
        action="version",
        version=f"%(prog)s {__version__}",
    )
    return parser


def default_message() -> str:
    return f"Notification from {socket.gethostname()} ({os.getcwd()})"


def main(argv: Sequence[str] | None = None) -> int:
    raw_argv = sys.argv[1:] if argv is None else list(argv)
    cli_args, cmd_args = split_argv(raw_argv)

    parser = build_parser()
    try:
        args = parser.parse_args(cli_args)
    except SystemExit as exc:
        return int(exc.code) if isinstance(exc.code, int) else 1

    if cmd_args is not None and len(cmd_args) == 0:
        print("notifyme: error: expected a command after `--`", file=sys.stderr)
        return 2
    if args.timeout <= 0:
        print("notifyme: error: --timeout must be greater than 0", file=sys.stderr)
        return 2
    if args.retries < 0:
        print("notifyme: error: --retries must be >= 0", file=sys.stderr)
        return 2
    if args.max_output < 0:
        print("notifyme: error: --max-output must be >= 0", file=sys.stderr)
        return 2

    image_paths = [Path(p) for p in args.image]
    try:
        cfg = load_config(Path(args.config) if args.config else None)
        if image_paths:
            validate_images(image_paths)
    except (ConfigError, NotifyError) as exc:
        print(f"notifyme: error: {exc}", file=sys.stderr)
        return 2

    if cmd_args is not None:
        result = run_command(cmd_args, max_output=args.max_output)
        text = format_run_notification(result, prefix_text=args.text)
        try:
            send_notification(
                cfg,
                text=text,
                image_paths=image_paths,
                timeout=args.timeout,
                retries=args.retries,
            )
        except NotifyError as exc:
            print(f"notifyme: warning: failed to send notification: {exc}", file=sys.stderr)
        return result.returncode

    text = args.text
    if (text is None or not text.strip()) and not image_paths:
        text = default_message()

    try:
        send_notification(
            cfg,
            text=text,
            image_paths=image_paths,
            timeout=args.timeout,
            retries=args.retries,
        )
    except NotifyError as exc:
        print(f"notifyme: error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
