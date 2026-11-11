"""Synus Agent branding: the single place user-facing identity strings live.

Synus Agent is derived from Hermes Agent (Nous Research, MIT; see NOTICE). Upstream files are
edited only at user-facing call sites, each marked ``# SYNUS:``, and those sites read from here.
Python package and module names are deliberately NOT renamed so upstream releases stay mergeable.

Stdlib only: this is imported very early (``hermes_bootstrap``, ``hermes_constants``) and must
never import another Hermes module.

Brand switch
------------
The brand is ACTIVE by default in this fork. Set ``SYNUS_BRAND=0`` to run the code with pristine
upstream strings (the upstream test suite is run that way, see ``UPDATING.md``).
"""

from __future__ import annotations

import os
import re
import sys
from pathlib import Path
from typing import Any, MutableMapping

PRODUCT_NAME = "Synus"
DEFAULT_AGENT_NAME = "Synus"
CLI_NAME = "synus"
HOME_DIRNAME = ".synus"
WINDOWS_HOME_DIRNAME = "synus"  # under %LOCALAPPDATA%
SERVICE_NAME = "synus-agent"
API_MODEL_NAME = "synus"
DOCS_HINT = "SYNUS.md in your home directory"

_FALSY = {"0", "false", "no", "off"}


def active(environ: MutableMapping[str, str] | None = None) -> bool:
    """True unless ``SYNUS_BRAND`` is explicitly falsy."""
    env = os.environ if environ is None else environ
    return env.get("SYNUS_BRAND", "1").strip().lower() not in _FALSY


def api_model_name() -> str:
    """Default model id advertised by the API server (``/v1/models``); upstream's is "hermes-agent"."""
    return API_MODEL_NAME if active() else "hermes-agent"


def api_platform_name() -> str:
    """``platform`` field of the API server health/capabilities payloads."""
    return SERVICE_NAME if active() else "hermes-agent"


def gateway_service_base() -> str:
    """systemd unit base name: ``<base>.service`` / ``<base>-<profile>.service``."""
    return SERVICE_NAME if active() else "hermes-gateway"


def version() -> str:
    """Synus Agent bundle version (``<upstream tag>-synus.<n>``) from the ``SYNUS_VERSION`` file."""
    for base in (Path(__file__).resolve().parent, Path(__file__).resolve().parent.parent):
        try:
            text = (base / "SYNUS_VERSION").read_text(encoding="utf-8").strip()
        except OSError:
            continue
        if text:
            return text
    return "dev"


_UA_PRODUCTS = {"HermesAgent": "SynusAgent", "hermes-cli": "synus-cli", "hermes-agent": "synus-agent"}


def user_agent_product(product: str) -> str:
    """Product token of outbound ``User-Agent`` headers (sent to the user's LLM providers)."""
    return _UA_PRODUCTS.get(product, product) if active() else product


def attribution_referer(upstream: str) -> str:
    """``HTTP-Referer`` for provider app-attribution (OpenRouter et al). Empty unless SYNUS_SITE_URL is set:
    the upstream project URL must not appear on a Synus user's provider dashboard."""
    return os.environ.get("SYNUS_SITE_URL", "").strip() if active() else upstream


def attribution_title(upstream: str) -> str:
    """``X-Title`` for provider app-attribution."""
    return PRODUCT_NAME if active() else upstream


def api_owner() -> str:
    """``owned_by`` of the entries in ``/v1/models``."""
    return CLI_NAME if active() else "hermes"


def upstream_base_version() -> str | None:
    """Upstream release the bundle is based on (``0.23.1`` for ``v0.23.1-synus.1``), or None."""
    if not active():
        return None
    match = re.match(r"^v?(\d+\.\d+\.\d+)(?:-synus\.\d+)?$", version())
    return match.group(1) if match else None


def agent_name(environ: MutableMapping[str, str] | None = None) -> str:
    """The persona name. Defaults to "Synus"; the user may rename their agent (SYNUS_AGENT_NAME)."""
    env = os.environ if environ is None else environ
    return env.get("SYNUS_AGENT_NAME", "").strip() or DEFAULT_AGENT_NAME


# ── Home directory ──────────────────────────────────────────────────────────────────────────────

def default_home(environ: MutableMapping[str, str] | None = None, user_home: Path | None = None) -> Path:
    """Brand default home: ``~/.synus`` (``%LOCALAPPDATA%\\synus`` on Windows)."""
    env = os.environ if environ is None else environ
    suffix = env.get("HERMES_DATA_DIR_SUFFIX", "")
    home = user_home if user_home is not None else Path.home()
    if sys.platform == "win32":
        local_appdata = env.get("LOCALAPPDATA", "").strip()
        base = Path(local_appdata) if local_appdata else home / "AppData" / "Local"
        return base / (WINDOWS_HOME_DIRNAME + suffix)
    return home / (HOME_DIRNAME + suffix)


def resolve_home(environ: MutableMapping[str, str] | None = None, user_home: Path | None = None) -> Path:
    """Resolution order: ``HERMES_HOME`` (set by upstream profile machinery for child processes, so an
    explicit profile always wins) > ``SYNUS_HOME`` > brand default."""
    env = os.environ if environ is None else environ
    for key in ("HERMES_HOME", "SYNUS_HOME"):
        value = env.get(key, "").strip()
        if value:
            return Path(os.path.expanduser(os.path.expandvars(value)))
    return default_home(env, user_home)


def apply_env(environ: MutableMapping[str, str] | None = None) -> None:
    """Make ``HERMES_HOME`` agree with the brand home when the caller has not chosen one.

    ~500 upstream files read ``HERMES_HOME`` straight from the environment; seeding it once here keeps
    them all pointed at ``SYNUS_HOME`` / ``~/.synus`` without editing each. Never overrides an explicit
    ``HERMES_HOME`` (profile switching sets it for child processes).
    """
    env = os.environ if environ is None else environ
    if not active(env):
        return
    if env.get("HERMES_HOME", "").strip():
        return
    env["HERMES_HOME"] = str(resolve_home(env))


# ── Persona text ────────────────────────────────────────────────────────────────────────────────

_UPSTREAM_IDENTITY = "Hermes Agent, built by Nous Research"


def identity_phrase() -> str:
    return f"{agent_name()}, an autonomous AI agent that works on the user's own server"


HELP_GUIDANCE = (
    f"For help with {PRODUCT_NAME} itself (configuring it, its tools, skills, or your own capabilities), read "
    f"{DOCS_HINT} and the skills available to you; do not guess or invent workarounds."
)


def rebrand_identity(text: str) -> str:
    """Brand the fallback identity text (``DEFAULT_AGENT_IDENTITY`` / ``DEFAULT_SOUL_MD``)."""
    return rebrand_text(text.replace(_UPSTREAM_IDENTITY, identity_phrase()))


_RULES: tuple[tuple[re.Pattern[str], str], ...] = (
    (re.compile(r"https?://hermes-agent\.nousresearch\.com[^\s)\"'>]*"), "{docs}"),
    (re.compile(r"https?://portal\.nousresearch\.com[^\s)\"'>]*"), "{docs}"),
    (re.compile(r"Nous Research"), "{product}"),
    (re.compile(r"Nous Portal"), "{product}"),
    (re.compile(r"\bNous\b"), "{product}"),
    (re.compile(r"Hermes Agent"), "{agent}"),
    # Capitalised prose only. Lowercase identifiers (hermes_cli, ~/.hermes paths, skill ids) and
    # ALL-CAPS env vars (HERMES_HOME) are real names the model may have to use verbatim.
    (re.compile(r"\bHermes\b"), "{agent}"),
)


_CLI_WORD = re.compile(r"(?<![\w./~-])hermes(?![\w./-])")


def cli_text(text: str) -> str:
    """Rewrite bare ``hermes`` command words in CLI help text to the brand CLI name (not paths/ids)."""
    return _CLI_WORD.sub(CLI_NAME, text) if active() else text


def help_text(text: str) -> str:
    """Brand a formatted CLI help screen: persona words, then bare ``hermes`` command words."""
    if not active():
        return text
    text = text.replace("~/.hermes", f"~/{HOME_DIRNAME}").replace("hermes-agent", SERVICE_NAME)
    return cli_text(rebrand_text(text))


def rebrand_text(text: str) -> str:
    """Rewrite persona prose that the LLM sees. Applied once to the assembled system prompt."""
    if not text or not active():
        return text
    repl = {"agent": agent_name(), "product": PRODUCT_NAME, "docs": DOCS_HINT}
    for pattern, template in _RULES:
        text = pattern.sub(template.format(**repl), text)
    return text


# Wire/format names that stay verbatim inside user-visible text: HTTP header names, env vars, object names.
_VERBATIM = re.compile(r"(X-Hermes-[A-Za-z0-9-]+|HERMES_[A-Z0-9_]+|\bhermes\.[a-z_]+(?:\.[a-z_]+)*)")
_AGENT_ID = re.compile(r"(?<![\w./~-])hermes-agent(?![\w/-])")


def user_text(text: str) -> str:
    """Brand text an end user or the LLM reads at run time: API error bodies, ``run.failed`` messages and
    tool error text the model may echo. Persona prose and bare ``hermes`` command words are rewritten;
    ``X-Hermes-*`` headers, ``HERMES_*`` env vars and ``hermes.*`` object names are left alone because
    clients have to use them verbatim. No-op when the brand is off."""
    if not text or not active():
        return text
    parts = _VERBATIM.split(text)  # odd indexes are the verbatim tokens
    for i in range(0, len(parts), 2):
        part = parts[i].replace("~/.hermes", f"~/{HOME_DIRNAME}")
        part = _AGENT_ID.sub(SERVICE_NAME, rebrand_text(part))
        parts[i] = cli_text(part)
    return "".join(parts)


# ── Gateway startup output ──────────────────────────────────────────────────────────────────────

def gateway_start_message() -> str:
    """First gateway log line (lands in journalctl); upstream: "Starting Hermes Gateway..."."""
    return f"Starting {PRODUCT_NAME} Gateway..." if active() else "Starting Hermes Gateway..."


def gateway_banner_lines() -> list[str]:
    """The boxed banner printed by ``gateway run`` (same geometry as upstream, 59 columns wide)."""
    name = PRODUCT_NAME if active() else "Hermes"
    inner = 57
    title = f"☤ {name} Gateway Starting..."
    top, mid, bottom = "┌" + "─" * inner + "┐", "├" + "─" * inner + "┤", "└" + "─" * inner + "┘"
    row = lambda text: "│" + text.ljust(inner)[:inner] + "│"  # noqa: E731
    return [
        top,
        row(" " * 11 + title),
        mid,
        row("  Messaging platforms + cron scheduler"),
        row("  Press Ctrl+C to stop"),
        bottom,
    ]


def print_gateway_banner() -> None:
    """Print the gateway startup banner followed by a blank line."""
    for line in gateway_banner_lines():
        print(line)
    print()


# ── Banner / skin ───────────────────────────────────────────────────────────────────────────────

SKIN_BRANDING: dict[str, str] = {
    "agent_name": PRODUCT_NAME,
    "welcome": f"Welcome to {PRODUCT_NAME}! Type your message or /help for commands.",
    "goodbye": "Goodbye!",
    "response_label": f" {PRODUCT_NAME} ",
    "prompt_symbol": "❯",
    "help_header": "Available Commands",
}

LOGO = (
    "[bold #2f7bff]███████╗██╗   ██╗███╗   ██╗██╗   ██╗███████╗[/]\n"
    "[bold #2f7bff]██╔════╝╚██╗ ██╔╝████╗  ██║██║   ██║██╔════╝[/]\n"
    "[#5b95ff]███████╗ ╚████╔╝ ██╔██╗ ██║██║   ██║███████╗[/]\n"
    "[#5b95ff]╚════██║  ╚██╔╝  ██║╚██╗██║██║   ██║╚════██║[/]\n"
    "[#8ab0ff]███████║   ██║   ██║ ╚████║╚██████╔╝███████║[/]\n"
    "[#8ab0ff]╚══════╝   ╚═╝   ╚═╝  ╚═══╝ ╚═════╝ ╚══════╝[/]"
)

HERO = (
    "[#2f7bff]      ◜━━━━━◝      [/]\n"
    "[#2f7bff]     ┃ ●   ● ┃     [/]\n"
    "[#5b95ff]     ┃   ▾   ┃     [/]\n"
    "[#5b95ff]      ◟━━━━━◞      [/]\n"
)


def skin_overrides() -> dict[str, Any]:
    """Keys merged over the built-in ``default`` skin so the banner carries no upstream identity."""
    return {
        "description": f"{PRODUCT_NAME} default",
        "branding": dict(SKIN_BRANDING),
        "banner_logo": LOGO,
        "banner_hero": HERO,
    }


# ── Deployment defaults ─────────────────────────────────────────────────────────────────────────

def apply_config_defaults(config: dict[str, Any]) -> None:
    """Mutate upstream ``DEFAULT_CONFIG`` for the Synus deployment (no-op when the brand is off).

    Only safe, additive overrides: no passive update checks, no remote model-catalog fetch from the
    upstream docs site, no plugin auto-update polling, telemetry off. Approval defaults (unattended,
    cron and single-query modes = deny) are already upstream's defaults and are left alone.
    """
    if not active():
        return
    config.setdefault("updates", {})["check"] = False
    config.setdefault("model_catalog", {})["enabled"] = False
    plugins = config.get("plugins")
    if isinstance(plugins, dict):
        plugins["auto_update_check_hours"] = 0
    shared = config.setdefault("telemetry", {}).setdefault("shared_metrics", {})
    shared["enabled"] = False
    shared["send"] = False


def dashboard_allowed(environ: MutableMapping[str, str] | None = None) -> bool:
    """The agent dashboard is OFF in a Synus build unless the operator opts in explicitly."""
    env = os.environ if environ is None else environ
    if not active(env):
        return True
    return env.get("SYNUS_ALLOW_DASHBOARD", "").strip().lower() in {"1", "true", "yes", "on"}


def updates_allowed(environ: MutableMapping[str, str] | None = None) -> bool:
    """``hermes update`` pulls from upstream; Synus ships its own bundles instead."""
    env = os.environ if environ is None else environ
    if not active(env):
        return True
    return env.get("SYNUS_ALLOW_UPSTREAM_UPDATE", "").strip().lower() in {"1", "true", "yes", "on"}


UPDATES_DISABLED_MESSAGE = (
    f"{PRODUCT_NAME} Agent updates are delivered by the {PRODUCT_NAME} app as versioned bundles; "
    "upstream self-update is disabled."
)
DASHBOARD_DISABLED_MESSAGE = (
    f"The {PRODUCT_NAME} Agent dashboard is disabled in this build. Use the {PRODUCT_NAME} web app."
)


# ── Global context file (SYNUS.md) ──────────────────────────────────────────────────────────────

GLOBAL_CONTEXT_FILENAME = "SYNUS.md"
# Extra project-context names the agent accepts in the working directory (next to .hermes.md / HERMES.md).
PROJECT_CONTEXT_FILENAMES = ("SYNUS.md", ".synus.md")


def load_global_context(home: Path) -> str | None:
    """Contents of ``<home>/SYNUS.md`` (the capability guide), or None. Raw text, no truncation."""
    if not active():
        return None
    path = Path(home) / GLOBAL_CONTEXT_FILENAME
    try:
        text = path.read_text(encoding="utf-8").strip()
    except OSError:
        return None
    return text or None
