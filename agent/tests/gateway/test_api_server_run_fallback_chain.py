"""Synus overlay: a run's own fallback chain (model_options.fallback_providers)."""
from gateway.platforms.api_server import _run_fallback_chain

M = "custom:synus-aa"
N = "custom:synus-bb"


def test_absent_key_keeps_configured_chain():
    cfg = [{"provider": "openrouter", "model": "x"}]
    assert _run_fallback_chain(cfg, None) is cfg
    assert _run_fallback_chain(cfg, {"reasoning_effort": "low"}) is cfg


def test_run_chain_replaces_managed_entries_keeps_hand_added():
    cfg = [{"provider": "openrouter", "model": "x"}, {"provider": M, "model": "stale"}]
    out = _run_fallback_chain(cfg, {"fallback_providers": [{"provider": N, "model": "m2"}]})
    assert out == [{"provider": "openrouter", "model": "x"}, {"provider": N, "model": "m2"}]


def test_empty_run_chain_clears_managed_and_none_when_nothing_left():
    cfg = [{"provider": M, "model": "stale"}]
    assert _run_fallback_chain(cfg, {"fallback_providers": []}) is None


def test_only_managed_providers_accepted_and_deduped():
    out = _run_fallback_chain(None, {"fallback_providers": [
        {"provider": "openai", "model": "gpt"},  # not a synus-managed provider: ignored
        {"provider": M, "model": "a"}, {"provider": M, "model": "a"}, {"provider": M, "model": ""}, "junk"]})
    assert out == [{"provider": M, "model": "a"}]


def test_concurrent_runs_do_not_share():
    a = _run_fallback_chain(None, {"fallback_providers": [{"provider": M, "model": "a"}]})
    b = _run_fallback_chain(None, {"fallback_providers": [{"provider": N, "model": "b"}]})
    assert a == [{"provider": M, "model": "a"}] and b == [{"provider": N, "model": "b"}]
