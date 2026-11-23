"""SYNUS: a hub run (API server) that failed before any model output keeps no prompt in its session, so a
retried mission cycle does not stack its prompt again; other platforms keep upstream #7100 behaviour."""

from __future__ import annotations

import asyncio

from gateway.synus_failed_turn import should_drop_failed_prompt, turn_has_output


def _persist(tmp_path, platform, failed, preload):
    from gateway.config import GatewayConfig
    from gateway.platforms.event import MessageEvent
    from gateway.run import GatewayRunner
    from gateway.session import SessionSource, SessionStore

    async def go():
        store = SessionStore(tmp_path / "sessions", GatewayConfig())
        runner = object.__new__(GatewayRunner)
        runner.session_store = store
        runner._session_db = object()  # agent_persisted defaults True

        async def noop(*args, **kwargs):
            return None

        runner._refresh_agent_cache_message_count = noop
        source = SessionSource(platform=platform, chat_id="c-" + platform.value, user_id="u")
        entry = store.get_or_create_session(source)
        sid = entry.session_id
        db = store._db_for_session_id(sid)
        for role, content in preload:
            db.append_message(sid, role, content)
        await runner._hmwa_persist_turn_transcript(
            event=MessageEvent(text="Keep working (cycle 3)", source=source, message_id=None),
            source=source, session_entry=entry, session_key=entry.session_key, agent_result=failed,
            agent_messages=failed.get("messages", []),
            prepared=runner._PreparedTurn([], "", "Keep working (cycle 3)", None, None, None, sid, "o"),
            response="x", agent_failed_early=True, hidden_reasoning_incomplete=False,
            is_context_overflow_failure=False,
        )
        rows = [(m["role"], m["content"]) for m in db.get_messages(sid) if m["role"] != "session_meta"]
        db.close()
        return rows

    return asyncio.run(go())


FAILED = {"failed": True, "final_response": "timeout", "error": "ReadTimeout", "messages": [],
          "history_offset": 0, "last_prompt_tokens": 0}
EARLIER = [("user", "cycle 2"), ("assistant", "did cycle 2")]


def test_api_server_failed_turn_without_output_drops_its_prompt(tmp_path):
    from gateway.config import Platform
    rows = _persist(tmp_path, Platform.API_SERVER, FAILED, EARLIER + [("user", "Keep working (cycle 3)")])
    assert rows == EARLIER  # the earlier answered turn is untouched; no prompt, no failure notice


def test_api_server_failed_turn_with_nothing_flushed_touches_nothing(tmp_path):
    from gateway.config import Platform
    assert _persist(tmp_path, Platform.API_SERVER, FAILED, EARLIER) == EARLIER


def test_other_platforms_keep_the_prompt(tmp_path):
    from gateway.config import Platform
    rows = _persist(tmp_path, Platform.TELEGRAM, FAILED, [("user", "Keep working (cycle 3)")])
    assert [r[0] for r in rows] == ["user", "assistant"]


def test_turn_with_tool_output_is_not_dropped():
    from gateway.config import Platform
    from types import SimpleNamespace
    call = {"id": "c1", "type": "function", "function": {"name": "x", "arguments": "{}"}}
    ran = {"failed": True, "history_offset": 0, "messages": [
        {"role": "user", "content": "go"}, {"role": "assistant", "content": "", "tool_calls": [call]},
        {"role": "tool", "tool_call_id": "c1", "content": "ok"}]}
    assert turn_has_output(ran)
    assert not should_drop_failed_prompt(SimpleNamespace(platform=Platform.API_SERVER), ran)
    assert should_drop_failed_prompt(SimpleNamespace(platform=Platform.API_SERVER), FAILED)
    assert not should_drop_failed_prompt(SimpleNamespace(platform=Platform.API_SERVER), {"failed": False})
