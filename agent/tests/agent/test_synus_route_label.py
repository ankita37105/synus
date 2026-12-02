"""Internal Synus hub route names never reach users in failure copy."""

import pytest

from agent.turn_failure_copy import SYNUS_ROUTE_LABEL, exhausted_copy, provider_label_for

HEX = "746b5f" + "ab12cd34ef56"


@pytest.mark.parametrize("route", [f"custom:synus-{HEX}", f"synus-{HEX}", f"Custom:Synus-{HEX.upper()}", "custom:synus-hub"])
def test_internal_synus_routes_get_plain_label(route):
    assert provider_label_for(route) == SYNUS_ROUTE_LABEL


def test_exhausted_copy_never_shows_hex():
    label = provider_label_for(f"custom:synus-{HEX}")
    text = exhausted_copy("rate_limit", label=label, attempts=3, summary="429")
    assert "your model keys via Synus" in text
    assert HEX not in text and "custom:" not in text


@pytest.mark.parametrize("name,expected", [("openai", "OpenAI"), ("anthropic", "Anthropic"), ("deepseek", "DeepSeek")])
def test_real_providers_stay_readable(name, expected):
    assert provider_label_for(name).lower() == expected.lower()
