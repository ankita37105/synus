"""Shared fixtures. Async code is driven with asyncio.run so no pytest-asyncio is needed."""
from __future__ import annotations

import asyncio
import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from nx_worker.config import Config  # noqa: E402


@pytest.fixture(name="run")
def run_fixture():
    return asyncio.run


@pytest.fixture
def cfg() -> Config:
    return Config(hub_url="http://hub.test", worker_token="tok-secret", worker_name="w1",
                  default_model="def-model", poll_wait_s=5, request_timeout_s=5)
