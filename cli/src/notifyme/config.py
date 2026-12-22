"""Configuration loading for notifyme CLI."""

from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path
from typing import Mapping

DEFAULT_CONFIG_PATH = Path.home() / ".config" / "notifyme.conf"


class ConfigError(Exception):
    """Raised when required configuration is missing or invalid."""


@dataclass(frozen=True)
class Config:
    api_key: str
    server_address: str


def parse_config_file(path: Path) -> dict[str, str]:
    """Parse a simple KEY=VALUE config file (compatible with shell sourcing)."""
    values: dict[str, str] = {}
    try:
        raw_text = path.read_text(encoding="utf-8")
    except OSError as exc:
        raise ConfigError(f"Failed to read config file {path}: {exc}") from exc

    for lineno, raw_line in enumerate(raw_text.splitlines(), start=1):
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export ") and "=" in line:
            line = line[len("export ") :].strip()
        if "=" not in line:
            raise ConfigError(f"Invalid line {lineno} in {path}: expected KEY=VALUE")
        key, val = line.split("=", 1)
        key = key.strip()
        val = val.strip()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
            val = val[1:-1]
        if key:
            values[key] = val
    return values


def load_config(
    config_path: Path | None = None,
    env: Mapping[str, str] | None = None,
) -> Config:
    """Load API_KEY and SERVER_ADDRESS from config file and environment variables.

    Environment variables override values from the config file.
    """
    environ = os.environ if env is None else env
    explicit_path = config_path is not None
    if config_path is None:
        env_cfg = environ.get("NOTIFYME_CONFIG", "").strip()
        path = Path(env_cfg).expanduser() if env_cfg else DEFAULT_CONFIG_PATH
    else:
        path = config_path.expanduser()

    file_values: dict[str, str] = {}
    if path.exists():
        file_values = parse_config_file(path)
    elif explicit_path:
        raise ConfigError(f"Config file not found: {path}")

    api_key = (environ.get("API_KEY") or "").strip() or file_values.get("API_KEY", "").strip()
    server_address = (
        (environ.get("SERVER_ADDRESS") or "").strip()
        or file_values.get("SERVER_ADDRESS", "").strip()
    )
    server_address = server_address.rstrip("/")

    missing = []
    if not api_key:
        missing.append("API_KEY")
    if not server_address:
        missing.append("SERVER_ADDRESS")
    if missing:
        raise ConfigError(
            f"Missing required configuration: {', '.join(missing)}. "
            f"Run /start with your NotifyMe Telegram bot and save notifyme.conf to {DEFAULT_CONFIG_PATH} "
            f"or export API_KEY and SERVER_ADDRESS in your environment."
        )

    if not (server_address.startswith("http://") or server_address.startswith("https://")):
        raise ConfigError(
            f"Invalid SERVER_ADDRESS {server_address!r}: must start with http:// or https://"
        )

    return Config(api_key=api_key, server_address=server_address)
