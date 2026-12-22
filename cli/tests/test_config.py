"""Tests for notifyme.config."""

from pathlib import Path

import pytest

from notifyme.config import ConfigError, load_config, parse_config_file


def test_parse_config_file_supports_comments_quotes_and_export(tmp_path: Path) -> None:
    conf = tmp_path / "notifyme.conf"
    conf.write_text(
        "# Comment line\n"
        "\n"
        'export API_KEY="nm_secret_123"\n'
        "SERVER_ADDRESS='https://notify.example.com/'\n",
        encoding="utf-8",
    )
    parsed = parse_config_file(conf)
    assert parsed == {
        "API_KEY": "nm_secret_123",
        "SERVER_ADDRESS": "https://notify.example.com/",
    }


def test_load_config_env_overrides_file(tmp_path: Path) -> None:
    conf = tmp_path / "notifyme.conf"
    conf.write_text(
        "API_KEY=nm_from_file\nSERVER_ADDRESS=http://file.local:8080/\n",
        encoding="utf-8",
    )
    cfg = load_config(
        config_path=conf,
        env={"API_KEY": "nm_from_env"},
    )
    assert cfg.api_key == "nm_from_env"
    assert cfg.server_address == "http://file.local:8080"


def test_load_config_env_only_without_file(tmp_path: Path) -> None:
    missing = tmp_path / "does-not-exist.conf"
    cfg = load_config(
        env={
            "NOTIFYME_CONFIG": str(missing),
            "API_KEY": "nm_env_only",
            "SERVER_ADDRESS": "https://bot.example.com/",
        }
    )
    assert cfg.api_key == "nm_env_only"
    assert cfg.server_address == "https://bot.example.com"


def test_load_config_explicit_missing_file_raises(tmp_path: Path) -> None:
    with pytest.raises(ConfigError, match="not found"):
        load_config(config_path=tmp_path / "missing.conf", env={})


def test_load_config_missing_keys_raises(tmp_path: Path) -> None:
    conf = tmp_path / "empty.conf"
    conf.write_text("# nothing here\n", encoding="utf-8")
    with pytest.raises(ConfigError, match="API_KEY, SERVER_ADDRESS"):
        load_config(config_path=conf, env={})


def test_load_config_invalid_scheme_raises(tmp_path: Path) -> None:
    conf = tmp_path / "bad.conf"
    conf.write_text("API_KEY=nm_1\nSERVER_ADDRESS=ftp://example.com\n", encoding="utf-8")
    with pytest.raises(ConfigError, match="http:// or https://"):
        load_config(config_path=conf, env={})
