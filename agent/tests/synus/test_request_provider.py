"""F1: on a Synus node the provider named in each run request must win over the config default.

synus-link writes one named entry per model key into ``providers:`` (``synus-<hex>``, key in
``SYNUS_KEY_<HEX>``) and may leave ``model.provider`` empty, pointed at another entry, or pointed at a
provider whose key is gone. The API server's agent factory must still build the agent for the
request's provider. Each case runs in a fresh interpreter against a real HERMES_HOME (no resolver mocks).
"""

from __future__ import annotations

import json
import textwrap
from pathlib import Path

import pytest

from tests.synus.conftest import run_ok

PROBE = textwrap.dedent(
    """
    import json, sys
    from unittest.mock import MagicMock, patch
    from gateway.config import PlatformConfig
    from gateway.platforms.api_server import APIServerAdapter

    req_provider, req_model = sys.argv[1], sys.argv[2]
    adapter = APIServerAdapter(PlatformConfig())
    with patch("run_agent.AIAgent") as agent_cls:
        agent_cls.return_value = MagicMock()
        try:
            adapter._create_agent(requested_provider=req_provider or None, requested_model=req_model or None)
        except Exception as exc:
            print(json.dumps({"error": "%s: %s" % (type(exc).__name__, exc)}))
            sys.exit(0)
        kw = agent_cls.call_args.kwargs
        print(json.dumps({k: kw.get(k) for k in ("model", "provider", "base_url", "api_key", "requested_provider")}))
    """
)


def _home(tmp_path: Path, default_provider: str, *, drop_key: str = "") -> Path:
    home = tmp_path / "synus-home"
    home.mkdir()
    (home / "config.yaml").write_text(textwrap.dedent(f"""\
        model:
          default: "alpha-model"
          provider: "{default_provider}"
          base_url: ""
        providers:
          synus-aaaa:
            name: "Alpha"
            api: "http://127.0.0.1:9/alpha/v1"
            key_env: "SYNUS_KEY_AAAA"
            model: "alpha-model"
          synus-bbbb:
            name: "Beta"
            api: "http://127.0.0.1:9/beta/v1"
            key_env: "SYNUS_KEY_BBBB"
            model: "beta-model"
        """), encoding="utf-8")
    keys = {"SYNUS_KEY_AAAA": "sk-alpha-test", "SYNUS_KEY_BBBB": "sk-beta-test"}
    keys.pop(drop_key, None)
    (home / ".env").write_text("".join(f"{k}={v}\n" for k, v in keys.items()), encoding="utf-8")
    return home


def _probe(run_py, tmp_path: Path, home: Path, provider: str, model: str) -> dict:
    script = tmp_path / "probe.py"
    script.write_text(PROBE, encoding="utf-8")
    code = (
        "import runpy, sys; sys.argv = [%r, %r, %r]; runpy.run_path(%r, run_name='__main__')"
        % (str(script), provider, model, str(script))
    )
    out = run_ok(run_py(code, {"HERMES_HOME": str(home)}))
    return json.loads(out.strip().splitlines()[-1])


@pytest.mark.parametrize("default_provider", ["custom:synus-aaaa", "synus-aaaa"])
def test_request_provider_beats_configured_default(run_py, tmp_path, default_provider):
    home = _home(tmp_path, default_provider)
    got = _probe(run_py, tmp_path, home, "synus-bbbb", "beta-model")
    assert "error" not in got, got
    assert got["model"] == "beta-model"
    assert "/beta/" in (got["base_url"] or ""), got
    assert got["api_key"] == "sk-beta-test"


def test_request_provider_works_with_empty_default(run_py, tmp_path):
    """Fresh node: overlay rendered ``model.provider: ""`` and the link only added providers entries."""
    home = _home(tmp_path, "")
    got = _probe(run_py, tmp_path, home, "synus-bbbb", "beta-model")
    assert "error" not in got, got
    assert "/beta/" in (got["base_url"] or ""), got
    assert got["api_key"] == "sk-beta-test"


def test_request_provider_works_when_default_key_is_gone(run_py, tmp_path):
    """The default names a provider whose key was removed; the request names a live one."""
    home = _home(tmp_path, "custom:synus-aaaa", drop_key="SYNUS_KEY_AAAA")
    got = _probe(run_py, tmp_path, home, "synus-bbbb", "beta-model")
    assert "error" not in got, got
    assert "/beta/" in (got["base_url"] or ""), got
    assert got["api_key"] == "sk-beta-test"


def test_default_used_when_request_names_no_provider(run_py, tmp_path):
    home = _home(tmp_path, "custom:synus-aaaa")
    got = _probe(run_py, tmp_path, home, "", "")
    assert "error" not in got, got
    assert "/alpha/" in (got["base_url"] or ""), got
    assert got["api_key"] == "sk-alpha-test"
