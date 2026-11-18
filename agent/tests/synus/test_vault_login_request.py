"""request_login / generated-password save_login / multi-account selection (docs/specs/VAULT-LOGIN-REQUEST.md)."""

from __future__ import annotations

import json
import types

import pytest

import tools.browser_vault_broker as bvb
from agent.redact import redact_registered_vault_values
from tools.clarify_gateway import _ClarifyEntry
from gateway.session_pending_controls import PendingControls

GENERATED_PW = "G3N-pw-Zq81xT-unique-4455"


def _item(item_id, label, username="", origin="https://proton.me", kind="login"):
    it = {"item_id": item_id, "type": kind, "label": label, "fields": ["username", "password"], "origins": [origin]}
    if username:
        it["username"] = username
    return it


class FakeBroker:
    def __init__(self, items=None, appear_after=0):
        self.items = list(items or [])
        self.hidden: list[dict] = []
        self.list_calls = 0
        self.appear_after = appear_after  # list() calls before ``hidden`` items become visible
        self.saved: list[tuple] = []
        self.logins: list[str] = []

    def list_items(self, type=None):
        self.list_calls += 1
        if self.hidden and self.list_calls > self.appear_after:
            return self.items + self.hidden
        return list(self.items)

    def save_login(self, origin, username, password, label=""):
        self.saved.append((origin, username, password, label))
        return {"pending_id": "p_1"}

    def login(self, item, cdp_url, target_id, start_url=None):
        self.logins.append(item)
        return {"origin": "https://proton.me", "logged_in": True, "cookies_applied": 2}


@pytest.fixture
def clock(monkeypatch):
    """Virtual time: sleep advances monotonic, so the 60 s poll runs instantly."""
    now = [1000.0]
    monkeypatch.setattr(bvb.time, "monotonic", lambda: now[0])
    monkeypatch.setattr(bvb.time, "sleep", lambda s: now.__setitem__(0, now[0] + s))
    return now


def _on_page(monkeypatch, origin):
    import tools.browser_vault_tool as bvt

    monkeypatch.setattr(bvt, "_current_page_origin", lambda tid: origin)
    monkeypatch.setattr(bvt, "_focus_bound_origin", lambda *a, **k: origin)


def _reply(answer, outcome="submitted", notice=None):
    r = {"answers": {"q0": answer}, "outcome": outcome}
    if notice:
        r["notice"] = notice
    return r


# ------------------------------------------------------------------ request_login

def test_request_login_asks_with_form_fields_and_returns_handle(clock):
    broker = FakeBroker()
    broker.hidden = [_item("i_new", "Proton - work")]
    broker.appear_after = 2  # visible on the third poll
    asked = []

    def cb(questions):
        asked.append(questions)
        return _reply(json.dumps({"vault_item_id": "i_new", "label": "Proton - work"}))

    out = json.loads(bvb.broker_request_login(broker, "https://proton.me/login?x=1", "", "SEO audit", cb))
    q = asked[0][0]
    assert q["form"] == "vault_login" and q["origin"] == "https://proton.me" and q["suggested_label"] == "proton.me"
    assert q["choices"] is None and "proton.me" in q["question"] and "SEO audit" in q["question"]
    assert out["success"] and out["handle"] == "i_new" and out["label"] == "Proton - work"
    assert broker.list_calls == 3


@pytest.mark.parametrize("answer", ["skip", "  SKIP ", "Skip", None])
def test_request_login_skip(answer):
    out = json.loads(bvb.broker_request_login(FakeBroker(), "https://proton.me", "", "", lambda q: _reply(answer)))
    assert not out["success"] and out["error_type"] == "user_skipped" and "skipped" in out["error"]


def test_request_login_timeout_means_not_synced_yet(clock):
    broker = FakeBroker()  # the item never shows up
    cb = lambda q: _reply(json.dumps({"vault_item_id": "i_gone", "label": "X"}))  # noqa: E731
    out = json.loads(bvb.broker_request_login(broker, "https://proton.me", "X", "", cb))
    assert not out["success"] and out["error_type"] == "not_synced"
    assert "has not reached this server" in out["error"]
    assert clock[0] - 1000.0 >= 60.0 and broker.list_calls >= 30


def test_request_login_other_text_is_a_failure_with_the_text():
    out = json.loads(bvb.broker_request_login(FakeBroker(), "https://proton.me", "", "", lambda q: _reply("vault is locked")))
    assert not out["success"] and out["error_type"] == "request_failed" and "vault is locked" in out["error"]


def test_request_login_unanswered_and_unavailable():
    out = json.loads(bvb.broker_request_login(
        FakeBroker(), "https://proton.me", "", "", lambda q: _reply(None, outcome="timed_out", notice="no reply in 90s")))
    assert out["error_type"] == "no_answer" and "no reply" in out["error"]
    assert json.loads(bvb.broker_request_login(FakeBroker(), "https://proton.me", "", "", None))["error_type"] == "prompt_unavailable"
    assert json.loads(bvb.broker_request_login(FakeBroker(), "not a url", "", "", lambda q: _reply("x")))["error_type"] == "invalid_url"


def test_tool_handler_routes_request_login_with_the_agents_clarify_callback(monkeypatch):
    import tools.browser_vault_tool as bvt

    broker = FakeBroker([_item("i_1", "Proton")])
    monkeypatch.setattr("agent.vault_backend.get_broker", lambda: broker)
    monkeypatch.setattr(bvb, "get_broker", lambda: broker)
    cb = lambda q: _reply(json.dumps({"vault_item_id": "i_1", "label": "Proton"}))  # noqa: E731
    out = json.loads(bvt._handle_vault({"action": "request_login", "url": "https://proton.me"}, task_id="t", clarify_callback=cb))
    assert out["success"] and out["handle"] == "i_1"
    props = bvt.BROWSER_VAULT_SCHEMA["parameters"]["properties"]
    assert {"username", "password", "purpose"} <= set(props) and "request_login" in props["action"]["enum"]


# ------------------------------------------------------------------ clarify wire fields

def test_pending_clarify_prompt_carries_form_fields():
    published = []
    events = types.SimpleNamespace(lock=__import__("threading").RLock(),
                                   publish=lambda sid, prompt, event_type: published.append((event_type, prompt)))
    controls = PendingControls(events)
    entry = _ClarifyEntry("c1", "sk", "I need a login", None,
                          extras={"form": "vault_login", "origin": "https://proton.me", "suggested_label": "proton.me",
                                  "evil": "dropped"})
    controls.register_clarify("sid", 1, entry)
    kind, prompt = published[0]
    assert kind == "clarify.request"
    assert prompt["form"] == "vault_login" and prompt["origin"] == "https://proton.me"
    assert prompt["suggested_label"] == "proton.me" and "evil" not in prompt
    plain = _ClarifyEntry("c2", "sk", "plain?", None)
    controls.register_clarify("sid", 1, plain)
    assert "form" not in published[1][1]


# ------------------------------------------------------------------ save_login with a generated password

def test_save_login_with_password_skips_prompt_and_registers_redaction(monkeypatch):
    from agent.vault_backends import unlock

    def boom(*a, **k):
        raise AssertionError("must not prompt")

    monkeypatch.setattr(unlock, "get_save_login_prompt_callback", boom)
    monkeypatch.setattr(unlock, "can_prompt_here", boom)
    registered: list[str] = []
    import agent.redact as redact

    real = redact.register_vault_redaction_value

    def spy(value):
        registered.append(value)
        return real(value)

    monkeypatch.setattr(redact, "register_vault_redaction_value", spy)
    _on_page(monkeypatch, "https://proton.me")
    broker = FakeBroker()
    orig_save = broker.save_login

    def save(*a, **k):
        assert GENERATED_PW in registered  # registered BEFORE the backend call
        return orig_save(*a, **k)

    broker.save_login = save
    out = bvb.broker_save_login(broker, "Proton - new", "t1", "https://proton.me/signup", "me@proton.me", GENERATED_PW)
    assert broker.saved == [("https://proton.me", "me@proton.me", GENERATED_PW, "Proton - new")]
    assert json.loads(out)["success"] and GENERATED_PW not in out
    assert GENERATED_PW not in redact_registered_vault_values(f"pw {GENERATED_PW}")


def test_save_login_with_password_refused_for_another_origin_than_the_page(monkeypatch):
    _on_page(monkeypatch, "https://evil.example")
    broker = FakeBroker()
    out = json.loads(bvb.broker_save_login(broker, "", "t1", "https://proton.me", "me@proton.me", GENERATED_PW))
    assert out["error_type"] == "origin_mismatch" and not broker.saved
    _on_page(monkeypatch, "")
    assert json.loads(bvb.broker_save_login(broker, "", "t1", "", "me@proton.me", GENERATED_PW))["error_type"] == "origin_mismatch"
    _on_page(monkeypatch, "https://proton.me")  # no url: the page origin is used
    assert json.loads(bvb.broker_save_login(broker, "", "t1", "", "me@proton.me", GENERATED_PW))["success"]


def test_request_login_question_names_the_current_site_when_different(monkeypatch):
    _on_page(monkeypatch, "https://evil.example")
    asked = []
    bvb.broker_request_login(FakeBroker(), "https://proton.me", "", "", lambda q: asked.append(q) or _reply("skip"), "t1")
    assert "I am on evil.example and need a login for proton.me" in asked[0][0]["question"]
    _on_page(monkeypatch, "https://proton.me")
    bvb.broker_request_login(FakeBroker(), "https://proton.me", "", "", lambda q: asked.append(q) or _reply("skip"), "t1")
    assert asked[1][0]["question"].startswith("I need a login for proton.me")


def test_save_login_with_password_needs_username(monkeypatch):
    _on_page(monkeypatch, "https://proton.me")
    broker = FakeBroker()
    out = json.loads(bvb.broker_save_login(broker, "", "t1", "https://proton.me", "", GENERATED_PW))
    assert out["error_type"] == "username_required" and not broker.saved


# ------------------------------------------------------------------ several accounts per site

@pytest.fixture
def multi(monkeypatch):
    monkeypatch.setattr(bvb, "_agent_page", lambda tid, origins: ("http://127.0.0.1:9222", "T1", ""))
    return FakeBroker([_item("i_a", "Proton - work", "Work@proton.me"), _item("i_b", "Proton - home", "home@proton.me"),
                       _item("i_c", "Other", "x@other.test", origin="https://other.test"),
                       _item("i_k", "Proton key", "", kind="env")])


def test_list_shows_username(multi):
    items = json.loads(bvb.broker_list(multi))["items"]
    assert items[0]["username"] == "Work@proton.me" and "username" not in items[3]
    no_username = FakeBroker([{"item_id": "i", "type": "login", "label": "L", "origins": ["https://a.test"]}])
    assert "username" not in json.loads(bvb.broker_list(no_username))["items"][0]  # tolerated when vaultd omits it


def test_login_picks_by_url_and_username_case_insensitively(multi):
    out = json.loads(bvb.broker_login(multi, "", "t", "https://proton.me/login", "work@PROTON.me"))
    assert out["success"] and multi.logins == ["i_a"]


def test_login_ambiguous_returns_candidates(multi):
    out = json.loads(bvb.broker_login(multi, "", "t", "https://proton.me/login"))
    assert not out["success"] and out["error_type"] == "ambiguous_login" and not multi.logins
    assert {(c["label"], c["username"]) for c in out["candidates"]} == {
        ("Proton - work", "Work@proton.me"), ("Proton - home", "home@proton.me")}
    assert "clarify" in out["error"]


def test_login_single_site_match_and_no_match(multi):
    assert json.loads(bvb.broker_login(multi, "", "t", "https://other.test"))["success"] and multi.logins == ["i_c"]
    out = json.loads(bvb.broker_login(multi, "", "t", "https://proton.me", "nobody@proton.me"))
    assert out["error_type"] == "no_match"


def test_exact_id_and_unique_label_still_work_and_duplicate_labels_list_candidates(multi):
    assert json.loads(bvb.broker_login(multi, "i_b", "t"))["success"]
    assert json.loads(bvb.broker_login(multi, "proton - work", "t"))["success"]
    multi.items.append(_item("i_d", "Proton - work", "again@proton.me"))
    out = json.loads(bvb.broker_login(multi, "Proton - work", "t"))
    assert out["error_type"] == "ambiguous_login" and len(out["candidates"]) == 2
