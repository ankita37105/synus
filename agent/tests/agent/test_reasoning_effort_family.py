"""Per-model-family reasoning-effort mapping for custom / OpenAI-compatible relays, and the
process-lifetime rejection cache (live bug: DeepSeek V4.1 400s on ``reasoning_effort: medium``)."""

import pytest

from agent import reasoning_effort as re_
from agent.error_classifier import is_reasoning_level_rejection


@pytest.fixture(autouse=True)
def _clean_rejection_cache():
    re_._REASONING_REJECTED_MODELS.clear()
    yield
    re_._REASONING_REJECTED_MODELS.clear()


def _custom_effort(model, effort):
    from providers import get_provider_profile

    profile = get_provider_profile("custom")
    _, top = profile.build_api_kwargs_extras(
        reasoning_config={"enabled": True, "effort": effort}, model=model, base_url="https://hub.example/v1"
    )
    return top.get("reasoning_effort")


@pytest.mark.parametrize(
    "model,effort,expected",
    [
        ("deepseek-v4.1", "medium", "high"),
        ("DeepSeek-V4.1", "minimal", "low"),
        ("deepseek/deepseek-v4.1", "xhigh", "xhigh"),
        ("deepseek-v4.1", "max", "max"),
        ("o3-mini", "xhigh", "xhigh"),  # only DeepSeek is clamped on relays
        ("gpt-5.6", "medium", "medium"),  # unknown family: untouched
        ("qwen3.8-plus", "medium", "medium"),
    ],
)
def test_custom_profile_maps_effort_per_family(model, effort, expected):
    assert _custom_effort(model, effort) == expected


def test_unknown_family_has_no_policy():
    assert re_.family_effort_policy("some-new-model") is None
    assert re_.family_effort_policy(None) is None


def test_other_families_keep_their_effort_on_relays():
    assert _custom_effort("kimi-k2.6", "medium") == "medium"
    assert _custom_effort("kimi-k3", "medium") == "medium"
    assert re_.family_effort_policy("gemini-4-pro") is None


def test_rejection_cache_is_case_insensitive_and_per_model():
    assert not re_.is_reasoning_rejected("Foo-1", "relay-a")
    re_.mark_reasoning_rejected("Foo-1", "relay-a")
    assert re_.is_reasoning_rejected("foo-1", "RELAY-A")
    assert not re_.is_reasoning_rejected("foo-2", "relay-a")
    re_.mark_reasoning_rejected(None, "relay-a")
    assert not re_.is_reasoning_rejected(None, "relay-a")


def test_rejection_is_scoped_to_route_and_effort():
    re_.mark_reasoning_rejected("foo-1", "https://relay-a/v1", "max")
    assert re_.is_reasoning_rejected("foo-1", "https://relay-a/v1", "max")
    assert re_.is_reasoning_rejected("foo-1", "https://relay-a/v1")  # any level
    assert not re_.is_reasoning_rejected("foo-1", "https://relay-a/v1", "medium")
    assert not re_.is_reasoning_rejected("foo-1", "https://relay-b/v1", "max")
    assert not re_.is_reasoning_rejected("foo-1", None, "max")


def test_rejection_expires(monkeypatch):
    now = [1000.0]
    monkeypatch.setattr(re_.time, "monotonic", lambda: now[0])
    re_.mark_reasoning_rejected("foo-1", "relay-a", "max")
    now[0] += re_.REASONING_REJECTION_TTL_SECONDS - 1
    assert re_.is_reasoning_rejected("foo-1", "relay-a", "max")
    now[0] += 2
    assert not re_.is_reasoning_rejected("foo-1", "relay-a", "max")
    assert not re_._REASONING_REJECTED_MODELS


def test_wire_config_dropped_only_for_same_route_model_and_effort():
    from types import SimpleNamespace

    from agent.chat_completion_helpers import _reasoning_config_for_wire

    def agent(base_url, effort="medium"):
        return SimpleNamespace(
            model="foo-1", base_url=base_url, provider="custom",
            reasoning_config={"enabled": True, "effort": effort},
        )

    cfg = {"enabled": True, "effort": "medium"}
    assert _reasoning_config_for_wire(agent("https://a/v1")) == cfg
    re_.mark_reasoning_rejected("foo-1", re_.reasoning_route_key("https://a/v1/", "custom"), "medium")
    assert _reasoning_config_for_wire(agent("https://a/v1")) is None
    assert _reasoning_config_for_wire(agent("https://b/v1")) == cfg
    assert _reasoning_config_for_wire(agent("https://a/v1", "high")) == {"enabled": True, "effort": "high"}


def test_deepseek_level_400_is_classified_as_reasoning_rejection():
    msg = (
        "reasoning_effort must be low, high, xhigh, max, or an integer within [1, 100] "
        "in chat_template_kwargs"
    )
    assert is_reasoning_level_rejection(msg)


def test_chat_template_kwargs_alone_is_not_a_reasoning_field():
    assert not is_reasoning_level_rejection("chat_template_kwargs must be one of the allowed keys")
