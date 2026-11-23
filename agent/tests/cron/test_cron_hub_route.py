"""Cron and auxiliary calls on a Synus server use the node's hub route when config names no provider."""

import logging
import sys

import pytest
import json

HUB_URL = "http://hub.example/api/node/llm/openai/v1"


def _write_config(home, *, provider, extra_providers=None):
    providers = {"synus-abc": {"name": "synus-hub", "api": HUB_URL, "api_key": "snl_node", "model": "m-hub"}}
    providers.update(extra_providers or {})
    (home / "config.yaml").write_text(json.dumps({
        "model": {"default": "m-hub", "provider": provider}, "providers": providers}), encoding="utf-8")


@pytest.fixture()
def profile_home(tmp_path):
    """A served non-launch profile: bound the way the cron ticker binds it, launch home untouched."""
    from hermes_constants import reset_hermes_home_override, set_hermes_home_override
    home = tmp_path / "profiles" / "worker"
    home.mkdir(parents=True)
    token = set_hermes_home_override(str(home))
    yield home
    reset_hermes_home_override(token)


def test_cron_resolves_hub_route_when_model_provider_is_cleared(profile_home):
    from cron.scheduler_hub_route import resolve_with_hub_fallback
    from hermes_cli.runtime_provider import resolve_runtime_provider

    _write_config(profile_home, provider="")
    runtime = resolve_with_hub_fallback(resolve_runtime_provider, requested=None, target_model="m-hub")
    assert runtime["base_url"] == HUB_URL
    assert runtime["api_key"] == "snl_node"


def test_cron_does_not_override_an_explicit_provider_or_use_task_routes(profile_home):
    from agent.synus_hub_route import node_hub_route

    task_key = "synus-" + b"tk_123".hex()
    (profile_home / "config.yaml").write_text(json.dumps({
        "model": {"default": "m", "provider": ""},
        "providers": {task_key: {"name": "synus-hub", "api": HUB_URL, "api_key": "snl_task"}}}), encoding="utf-8")
    assert node_hub_route() is None  # a per-task token dies with its task

    _write_config(profile_home, provider="")
    from cron.scheduler_hub_route import resolve_with_hub_fallback
    seen = []

    def resolve(**kw):
        seen.append(kw["requested"])
        from hermes_cli.auth import AuthError
        raise AuthError("nope", code="invalid_provider")

    with pytest.raises(Exception):
        resolve_with_hub_fallback(resolve, requested="openrouter")
    assert seen == ["openrouter"]


def test_preflight_passes_with_hub_route(profile_home):
    from cron.scheduler_preflight import _preflight_check_provider_key

    _write_config(profile_home, provider="")
    assert _preflight_check_provider_key({"id": "j"}, {}) is None


def test_aux_main_provider_is_the_hub_route_and_nous_warns_once(profile_home, caplog):
    from agent import auxiliary_client as aux

    _write_config(profile_home, provider="")
    assert aux._read_main_provider() == "custom:synus-abc"
    assert aux._read_main_model() == "m-hub"

    # A named provider in config keeps its own model: the hub's model never leaks onto it.
    (profile_home / "config.yaml").write_text(json.dumps({
        "model": {"default": "", "provider": "openrouter"}, "providers": {
            "synus-abc": {"name": "synus-hub", "api": HUB_URL, "api_key": "snl_node", "model": "m-hub"}}}),
        encoding="utf-8")
    assert aux._read_main_model() == ""

    aux._nous_warned_messages.clear()
    with caplog.at_level(logging.WARNING, logger=aux.logger.name):
        for _ in range(5):
            aux._warn_nous_once("Auxiliary Nous client unavailable: no Nous authentication found (run: hermes auth).")
    assert sum("Auxiliary Nous client unavailable" in r.getMessage() for r in caplog.records) == 1
