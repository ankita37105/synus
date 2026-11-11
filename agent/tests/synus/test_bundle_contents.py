"""What ships in the Synus bundle (``build_bundle.sh --list`` prints the exact selection)."""

from __future__ import annotations

import re
import shutil
import subprocess

import pytest

from tests.synus.conftest import REPO_ROOT

BASH = shutil.which("bash")
pytestmark = pytest.mark.skipif(BASH is None, reason="bash not available")


@pytest.fixture(scope="module")
def shipped() -> list[str]:
    script = (REPO_ROOT / "scripts" / "synus" / "build_bundle.sh").as_posix()
    proc = subprocess.run([BASH, script, "--list"], cwd=REPO_ROOT, capture_output=True, text=True,
                          encoding="utf-8", timeout=300)
    assert proc.returncode == 0, proc.stderr
    paths = [line for line in proc.stdout.splitlines() if line]
    assert len(paths) > 1000
    return paths


REQUIRED = [
    "LICENSE", "NOTICE", "SYNUS_VERSION", "synus_brand.py", "pyproject.toml", "overlay/SOUL.md",
    "overlay/SYNUS.md", "overlay/config/config.yaml.tmpl", "scripts/synus/install_overlay.sh",
    "scripts/synus/build_bundle.sh",
]

# Prefixes (directories end with "/") or exact names that must not ship.
EXCLUDED = [
    "tests/", "apps/", "website/", "ui-tui/", "web/", "assets/", "docker/", "nix/", ".github/", "evals/",
    "plugins/hermes-achievements/", "skills/autonomous-ai-agents/hermes-agent/",
    "README.es.md", "README.zh-CN.md", "README.ur-pk.md", "CONTRIBUTING.md", "CONTRIBUTING.es.md",
    "SECURITY.md", "SECURITY.es.md", "AGENTS.md", "SOUL.md", "Dockerfile", "docker-compose.yml",
    "flake.nix", "setup-hermes.sh", ".coderabbit.yaml", ".hadolint.yaml", ".mailmap",
]


@pytest.mark.parametrize("path", REQUIRED)
def test_required_paths_ship(shipped, path):
    assert path in shipped


@pytest.mark.parametrize("prefix", EXCLUDED)
def test_excluded_paths_are_absent(shipped, prefix):
    hits = [p for p in shipped if (p.startswith(prefix) if prefix.endswith("/") else p == prefix)]
    assert hits == []


def test_no_readme_variants_or_nested_agent_guides_ship(shipped):
    # The only README in the archive is the stub build_bundle.sh generates; no upstream translations.
    assert not [p for p in shipped if re.match(r"^README[^/]*\.md$", p)]
    assert not [p for p in shipped if p.rsplit("/", 1)[-1] == "AGENTS.md"]


def test_scripts_dir_ships_only_synus_and_whatsapp_bridge(shipped):
    assert {p.split("/")[1] for p in shipped if p.startswith("scripts/")} <= {"synus", "whatsapp-bridge"}


def test_nothing_shipped_imports_an_excluded_plugin(shipped):
    needle = re.compile(r"hermes[-_]achievements")
    offenders = []
    for rel in shipped:
        if rel.endswith((".py", ".yaml", ".yml", ".toml", ".json")) and not rel.startswith("scripts/synus/"):
            try:
                text = (REPO_ROOT / rel).read_text(encoding="utf-8", errors="ignore")
            except OSError:
                continue
            if needle.search(text):
                offenders.append(rel)
    assert offenders == []
