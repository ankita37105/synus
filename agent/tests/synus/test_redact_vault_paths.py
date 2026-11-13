"""Synus secret stores (secrets/env.json, /var/lib/synus-vault) are fully redacted in terminal output."""

import pytest

from agent.redact import _is_secret_file_arg, redact_terminal_output

ENV_JSON = '[{"id":"s1","label":"Shop","site_url":"https://shop.example","username":"bob","password":"hunter2hunter2","extra":"JBSWY3DPEHPK3PXP"}]'


@pytest.mark.parametrize(
    "path",
    [
        "/home/synus/.synus/secrets/env.json",
        "/home/synus/.synus/secrets/anything.dat",
        "$SYNUS_HOME/secrets/env.json",
        "${SYNUS_HOME}/secrets/x",
        "/srv/other/secrets/env.json",
        "/var/lib/synus-vault/records/abc.rec",
        "/var/lib/synus-vault",
        '"/home/synus/.synus/secrets/env.json"',
    ],
)
def test_vault_paths_are_secret_file_args(path):
    assert _is_secret_file_arg(path)


@pytest.mark.parametrize("path", ["/home/synus/project/env.json", "/home/synus/.synus/notes.txt", "/var/lib/synus-vaultish/x", "/tmp/secrets-notes.txt"])
def test_ordinary_paths_are_not_secret(path):
    assert not _is_secret_file_arg(path)


def test_synus_home_env_resolves_secrets_dir(monkeypatch, tmp_path):
    monkeypatch.setenv("SYNUS_HOME", str(tmp_path / "h"))
    assert _is_secret_file_arg(str(tmp_path / "h" / "secrets" / "env.json"))
    assert not _is_secret_file_arg(str(tmp_path / "h" / "logs" / "a.log"))


@pytest.mark.parametrize(
    "cmd",
    [
        "cat /home/synus/.synus/secrets/env.json",
        "cat $SYNUS_HOME/secrets/env.json",
        "head -n 5 /var/lib/synus-vault/records/x",
        "grep password /home/synus/.synus/secrets/env.json",
    ],
)
def test_terminal_output_of_secret_store_is_fully_redacted(cmd):
    out = redact_terminal_output(ENV_JSON, cmd, force=True)
    for leaked in ("hunter2", "JBSWY3DP", "bob", "shop.example"):
        assert leaked not in out
    assert "redacted" in out


def test_other_secret_file_json_fields_masked():
    out = redact_terminal_output('{"password": "hunter2hunter2", "token": "abcdefghijklmnop12345"}', "cat /srv/app/.env", force=True)
    assert "hunter2hunter2" not in out and "abcdefghijklmnop12345" not in out


def test_unrelated_command_untouched():
    assert redact_terminal_output("hello world", "echo hello world", force=True) == "hello world"
