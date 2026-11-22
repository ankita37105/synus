"""SYNUS: Bypass on POST /v1/runs needs a synus-link grant file (gateway/platforms/api_server_bypass_grant.py).

The agent can read API_SERVER_KEY and call its own API server, so ``approval_mode: "off"`` alone must
not switch approvals off. The grant is a file another OS user wrote; these tests pin that contract.
"""

from __future__ import annotations

import hashlib
import json
import os
import secrets
import time

import pytest

from gateway.platforms import api_server_bypass_grant as grant
from gateway.platforms.api_server_runs import _run_approval_bypass

BODY = {"approval_mode": "off", "subagent_auto_approve": True}
SESSION = "synus:thread-42"


@pytest.fixture(autouse=True)
def _fresh_used(monkeypatch):
    monkeypatch.setattr(grant, "_used", {})


def _token() -> str:
    return secrets.token_hex(32)


def _write_grant(directory, token, *, session_key=SESSION, expires_in=300.0, mode=0o644, payload=None):
    path = directory / hashlib.sha256(token.encode("ascii")).hexdigest()
    body = payload if payload is not None else {"session_key": session_key, "expires_at": time.time() + expires_in}
    path.write_text(json.dumps(body) if not isinstance(body, str) else body, encoding="utf-8")
    os.chmod(path, mode)
    return path


@pytest.fixture
def grant_dir(tmp_path, monkeypatch):
    d = tmp_path / "grants"
    d.mkdir()
    monkeypatch.setenv("SYNUS_BYPASS_GRANT_DIR", str(d))
    return d


@pytest.fixture
def link_owned(monkeypatch):
    """Files the test writes are owned by the test's uid; pretend the agent runs as another uid so
    they look like synus-link's files (the agent-owned case is tested with the real uid)."""
    monkeypatch.setattr(grant, "_agent_uid", lambda: os.geteuid() + 1)


# ---- host-independent contract (the file read is replaced by a fixed payload) ---------------------

@pytest.fixture
def payload(monkeypatch):
    state = {"payload": {"session_key": SESSION, "expires_at": time.time() + 300}}
    monkeypatch.setattr(grant, "_read_grant", lambda _p: (state["payload"], "") if state["payload"] else (None, "x"))
    return state


@pytest.mark.parametrize("token", [None, "", "ab" * 31, "AB" * 32, "zz" * 32, "abc" * 31, 1234, "ab" * 32 + "\n"])
def test_malformed_tokens_are_refused(payload, token):
    assert grant.verify_bypass_grant(token, SESSION) is not None
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


def test_valid_grant_turns_bypass_on_once(payload):
    token = _token()
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (True, True)
    # Single use for run start: the same token never starts a second Bypass run in this process.
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


def test_only_the_requested_flags_are_granted(payload):
    assert _run_approval_bypass({"subagent_auto_approve": True, "bypass_grant": _token()}, SESSION) == (False, True)
    # A grant without the fields switches nothing on (and is not consumed).
    token = _token()
    assert _run_approval_bypass({"bypass_grant": token}, SESSION) == (False, False)
    assert grant.verify_bypass_grant(token, SESSION) is None


@pytest.mark.parametrize("session_key", [None, "", "synus:thread-43", SESSION + " "])
def test_session_key_must_match(payload, session_key):
    assert _run_approval_bypass({**BODY, "bypass_grant": _token()}, session_key) == (False, False)


@pytest.mark.parametrize("bad", [
    {"session_key": SESSION, "expires_at": 1},
    {"session_key": SESSION},
    {"session_key": SESSION, "expires_at": "9999999999"},
    {"session_key": SESSION, "expires_at": True},
    {"expires_at": 9_999_999_999},
    {"session_key": 42, "expires_at": 9_999_999_999},
])
def test_expired_or_incomplete_grants_are_refused(payload, bad):
    payload["payload"] = bad
    assert _run_approval_bypass({**BODY, "bypass_grant": _token()}, SESSION) == (False, False)


def test_refusal_logs_a_warning(payload, caplog):
    payload["payload"] = None
    with caplog.at_level("WARNING", logger="gateway.platforms.api_server"):
        assert _run_approval_bypass({**BODY, "bypass_grant": _token()}, SESSION) == (False, False)
    assert any("normal approvals" in r.getMessage() for r in caplog.records)


# ---- real grant files (ownership / permission checks need a POSIX host) ---------------------------

@pytest.mark.platforms("posix")
def test_link_owned_grant_file_is_accepted(grant_dir, link_owned):
    token = _token()
    _write_grant(grant_dir, token)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (True, True)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
def test_agent_owned_grant_file_is_refused(grant_dir):
    token = _token()
    _write_grant(grant_dir, token)  # written by this uid == the agent's uid
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
@pytest.mark.parametrize("mode", [0o664, 0o646, 0o666])
def test_group_or_world_writable_grant_file_is_refused(grant_dir, link_owned, mode):
    token = _token()
    _write_grant(grant_dir, token, mode=mode)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
def test_symlinked_grant_file_is_refused(grant_dir, link_owned, tmp_path):
    token = _token()
    real = _write_grant(tmp_path, token)
    os.symlink(real, grant_dir / real.name)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
def test_hard_linked_grant_file_is_refused(grant_dir, link_owned, tmp_path):
    token = _token()
    real = _write_grant(tmp_path, token)
    os.link(real, grant_dir / real.name)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
@pytest.mark.parametrize("raw", ["not json", "[1, 2]", json.dumps({"session_key": SESSION, "expires_at": 1})])
def test_bad_grant_content_is_refused(grant_dir, link_owned, raw):
    token = _token()
    _write_grant(grant_dir, token, payload=raw)
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
def test_grant_for_another_token_does_not_match(grant_dir, link_owned):
    _write_grant(grant_dir, _token())
    assert _run_approval_bypass({**BODY, "bypass_grant": _token()}, SESSION) == (False, False)


@pytest.mark.platforms("posix")
def test_directory_named_like_a_grant_is_refused(grant_dir, link_owned):
    token = _token()
    (grant_dir / hashlib.sha256(token.encode("ascii")).hexdigest()).mkdir()
    assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)


@pytest.mark.platforms("windows")
def test_grants_fail_closed_on_windows(grant_dir):
    token = _token()
    path = _write_grant(grant_dir, token, mode=0o444)
    try:
        assert _run_approval_bypass({**BODY, "bypass_grant": token}, SESSION) == (False, False)
    finally:
        os.chmod(path, 0o644)
