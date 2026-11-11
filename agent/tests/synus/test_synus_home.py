"""SYNUS_HOME / default home resolution."""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

import synus_brand
from tests.synus.conftest import run_ok


def test_explicit_hermes_home_beats_synus_home(tmp_path):
    env = {"HERMES_HOME": str(tmp_path / "profile"), "SYNUS_HOME": str(tmp_path / "synus")}
    assert synus_brand.resolve_home(env) == tmp_path / "profile"


def test_synus_home_beats_default(tmp_path):
    assert synus_brand.resolve_home({"SYNUS_HOME": str(tmp_path / "synus")}) == tmp_path / "synus"


def test_default_home_is_brand_dir(tmp_path):
    home = synus_brand.resolve_home({"LOCALAPPDATA": str(tmp_path / "lad")}, user_home=tmp_path)
    expected = (tmp_path / "lad" / "synus") if sys.platform == "win32" else (tmp_path / ".synus")
    assert home == expected


def test_data_dir_suffix_is_honoured(tmp_path):
    home = synus_brand.default_home({"HERMES_DATA_DIR_SUFFIX": "-x", "LOCALAPPDATA": str(tmp_path)}, tmp_path)
    assert home.name.endswith("-x")


def test_apply_env_seeds_hermes_home_from_synus_home(tmp_path):
    env = {"SYNUS_HOME": str(tmp_path / "s")}
    synus_brand.apply_env(env)
    assert env["HERMES_HOME"] == str(tmp_path / "s")


def test_apply_env_never_overrides_explicit_hermes_home(tmp_path):
    env = {"SYNUS_HOME": str(tmp_path / "s"), "HERMES_HOME": str(tmp_path / "p")}
    synus_brand.apply_env(env)
    assert env["HERMES_HOME"] == str(tmp_path / "p")


def test_apply_env_is_a_noop_when_brand_off(tmp_path):
    env = {"SYNUS_BRAND": "0", "SYNUS_HOME": str(tmp_path / "s")}
    synus_brand.apply_env(env)
    assert "HERMES_HOME" not in env


@pytest.mark.parametrize("value, expected", [(None, True), ("1", True), ("true", True), ("0", False), ("off", False)])
def test_brand_switch(value, expected):
    env = {} if value is None else {"SYNUS_BRAND": value}
    assert synus_brand.active(env) is expected


def test_process_uses_synus_home(run_py, tmp_path):
    target = tmp_path / "custom-home"
    out = run_ok(run_py("import hermes_constants as c; print(c.get_hermes_home())", {"SYNUS_HOME": str(target)}))
    assert Path(out.strip()) == target


def test_process_defaults_to_dot_synus(run_py):
    out = run_ok(run_py("import hermes_constants as c; print(c.get_hermes_home())"))
    home = Path(out.strip())
    assert home.name in {".synus", "synus"}
    assert run_py.fake_home in home.parents


def test_hermes_home_still_wins_in_process(run_py, tmp_path):
    out = run_ok(run_py("import hermes_constants as c; print(c.get_hermes_home())",
                        {"SYNUS_HOME": str(tmp_path / "a"), "HERMES_HOME": str(tmp_path / "b")}))
    assert Path(out.strip()) == tmp_path / "b"


def test_brand_off_restores_upstream_default(run_py):
    out = run_ok(run_py("import hermes_constants as c; print(c.get_hermes_home())", {"SYNUS_BRAND": "0"}))
    assert Path(out.strip()).name in {".hermes", "hermes"}


@pytest.mark.skipif(sys.platform == "win32", reason="systemd unit naming is POSIX-only")
def test_service_name_follows_default_home(run_py):
    out = run_ok(run_py("from hermes_cli import gateway as g; print(g.get_service_name())"))
    assert out.strip() == synus_brand.SERVICE_NAME
