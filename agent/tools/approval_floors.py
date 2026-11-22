"""Pre-gate floors for :mod:`tools.approval`: decisions that never reach a prompt.

Unconditional blocks (hardline, ``sudo -S`` password piping, the user's own
``approvals.deny`` globs) and the permanent command allowlist match. All of
them run BEFORE yolo / ``approvals.mode: off`` / cron approve-mode; the
allowlist runs after. Session state stays in ``tools.approval`` and is read
through it at call time.
"""

import fnmatch
import logging
import re
import time
import uuid
from tools import approval_context as _ctx
from utils import unlink_files_older_than
from tools.approval_detection import (
    _MALFORMED_EXEC_DESCRIPTION, _PARSER_LIMIT_DESCRIPTION, _deny_command_variants)

logger = logging.getLogger("tools.approval")


def _match_user_deny_rule(command: str) -> str | None:
    """Return the matching ``approvals.deny`` glob, or None. User-defined fnmatch
    globs that block unconditionally — like the hardline floor, a match fires
    BEFORE the yolo / mode=off bypass ("never let the agent run this, even under
    yolo"). Case-insensitive, run over the same normalized/deobfuscated variants
    the dangerous-pattern detector uses so quoting tricks (``r\\m``,
    ``git st""atus``) can't sidestep a rule."""
    try:
        # SYNUS: under a Bypass run the rules come from the process-start copy (+ live additions).
        deny_patterns = _ctx.floor_deny_patterns()
    except Exception:
        return None
    globs = [p.strip() for p in deny_patterns if isinstance(p, str) and p.strip()]
    if not globs:
        return None
    for command_variant in _deny_command_variants(command):
        candidate = command_variant.lower().strip()
        for pattern in globs:
            if fnmatch.fnmatchcase(candidate, pattern.lower()):
                return pattern
    return None


def _user_deny_block_result(pattern: str) -> dict:
    """Build the standard block result for an ``approvals.deny`` match."""
    return {"approved": False, "user_deny": True, "message": (
        f"BLOCKED: this command matches the user-defined deny rule "
        f"'{pattern}' (approvals.deny in config.yaml). It cannot be "
        "executed via the agent — not even with --yolo, /yolo, or "
        "approvals.mode=off. Do NOT retry or rephrase this command; the user has explicitly forbidden it.")}


def _save_blocked_payload(command: str) -> str | None:
    """Persist a parser-limit-blocked command as a runnable script. That block
    fires on payload SIZE/shape, not the operation — usually a legitimate script
    the model inlined. Saving it makes recovery one turn (`bash <file>`) instead
    of two, and is strictly safer than the hint-only path: the file goes through
    the normal execution pipeline (including the referenced-script content guard)
    and nothing runs here. Returns the path, or None on any failure (hint falls
    back to write_file)."""
    try:
        from hermes_constants import get_hermes_home
        script_dir = get_hermes_home() / "cache" / "blocked-scripts"
        script_dir.mkdir(parents=True, exist_ok=True)
        # Opportunistic cleanup: blocked payloads older than 7 days.
        unlink_files_older_than(script_dir, "blocked-*.sh", 7 * 86400)
        path = script_dir / f"blocked-{int(time.time())}-{uuid.uuid4().hex[:8]}.sh"
        path.write_text(
            "#!/usr/bin/env bash\n"
            "# Auto-saved by Hermes: this command exceeded the inline command\n"
            "# parser limit and was blocked from direct execution. Review it,\n"
            f"# then run it via: bash {path}\n" + command + ("" if command.endswith("\n") else "\n"),
            # Force UTF-8 + lossy decode so non-UTF-8 child output can't crash the gateway thread on
            # locale-mismatched Windows (#53137).
            # Force UTF-8 + lossy decode so non-UTF-8 child output can't crash the gateway thread on
            # locale-mismatched Windows (#53137).
            # Force UTF-8 + lossy decode so non-UTF-8 child output can't crash the gateway thread on
            # locale-mismatched Windows (#53137).
            encoding="utf-8", errors="replace",
        )
        return str(path)
    except Exception:
        logger.debug("failed to save blocked payload", exc_info=True)
        return None


_RECOVERY_PREFIX = (
    " RECOVERY: this block fires on oversized/unparseable inline "
    "command payloads (heredocs, giant one-liners), not on the operation itself. "
)


def _hardline_block_result(description: str, command: str = "") -> dict:
    """Build the standard block result for a hardline match."""
    message = (
        f"BLOCKED (hardline): {description}. "
        "This command is on the unconditional blocklist and cannot "
        "be executed via the agent — not even with --yolo, /yolo, "
        "approvals.mode=off, or cron approve mode. If you genuinely "
        "need to run it, run it yourself in a terminal outside the agent."
    )
    # The parser-limit block is almost always a giant inline payload, not a forbidden operation, and is typically
    # followed by blind rephrase retries — point at the saved script (or the write_file recipe).
    if description in (_PARSER_LIMIT_DESCRIPTION, _MALFORMED_EXEC_DESCRIPTION):
        saved = _save_blocked_payload(command) if command else None
        if saved:
            message += _RECOVERY_PREFIX + (
                f"Your command was saved to {saved} — review it, then run: terminal(command=\"bash {saved}\"). "
                "Do not retry inline."
            )
        else:
            message += _RECOVERY_PREFIX + (
                "Write the script to a file with write_file, "
                "then run it: terminal(command=\"bash /path/script.sh\") or "
                "\"python3 /path/script.py\". Do not retry inline."
            )
    return {"approved": False, "hardline": True, "message": message}


def _sudo_stdin_block_result(description: str) -> dict:
    """Build the standard block result for sudo stdin guard."""
    return {"approved": False, "message": (
        f"BLOCKED: {description}. "
        "Do not pipe passwords to 'sudo -S' — this is a brute-force "
        "attack vector. Set SUDO_PASSWORD in your .env file if the "
        "agent needs passwordless sudo, or run the sudo command manually in your own terminal.")}


# Shell control characters that make a command compound when they appear OUTSIDE quotes. Inside quotes they are
# literal to the outer shell — but they become executable again if an option like `-c`/`-e`/`--eval` (or a git `-c
# alias.x=!...`) hands the quoted argument to another interpreter, so quoted control chars only disqualify a command
# when such an option is present.
# Port of can1357/oh-my-pi#7553.
_SHELL_CONTROL_CHARS = frozenset("\n\r;&|<>`$()")

_REINTERPRETED_ARGUMENT_RE = re.compile(r"(?:^|[ \t])(?:-[^-\s]*[ce]|--(?:command|eval))(?:[= \t]|$)")


def _has_allowlist_shell_operator(command: str) -> bool:
    """Return True when a command is too compound for the allowlist shortcut.
    Quote-aware: metacharacters inside quotes or behind a backslash are literal
    arguments (``cargo bench -- '^a(b|c)$'``), not shell syntax. Still
    disqualifying: ``$`` or backtick inside DOUBLE quotes (expansion stays
    active), and any quoted/escaped control character when the command also
    carries a ``-c``/``-e``/``--command``/``--eval``-style option that would
    hand the quoted text to another interpreter."""
    command = command or ""
    quote = None  # None | "'" | '"'
    has_reinterpretable = False
    i = 0
    n = len(command)
    while i < n:
        ch = command[i]
        if ch == "\\" and quote != "'":
            nxt = command[i + 1] if i + 1 < n else ""
            if nxt in _SHELL_CONTROL_CHARS:
                has_reinterpretable = True
            i += 2
            continue
        if quote is not None:
            if ch == quote:
                quote = None
            elif quote == '"' and ch in ("`", "$"):
                return True  # expansion is active inside double quotes
            elif ch in _SHELL_CONTROL_CHARS:
                has_reinterpretable = True
        elif ch in ("'", '"'):
            quote = ch
        elif ch == "$":
            # Unquoted $ is only compound when it opens a substitution ("$HOME"
            # stays simple, matching the historical `\$\(` behavior).
            if i + 1 < n and command[i + 1] == "(":
                return True
        elif ch in _SHELL_CONTROL_CHARS and ch not in "()":
            return True
        i += 1
    # An unterminated quote means we can't reason about the command shape.
    if quote is not None:
        return True
    return has_reinterpretable and bool(_REINTERPRETED_ARGUMENT_RE.search(command))


def _matching_permanent_allowlist_entry(command: str) -> str | None:
    """The command_allowlist entry matching this exact command text or as a glob, or None.
    Permanent approvals historically store dangerous-pattern keys such as
    ``recursive delete``; manual entries are command text, possibly with
    shell-style wildcards like ``podman *``."""
    from tools import approval as _a
    command = (command or "").strip()
    if not command or _has_allowlist_shell_operator(command):
        return None
    with _a._lock:
        patterns = tuple(_a._permanent_set())
    for pattern in patterns:
        pattern = pattern.strip() if isinstance(pattern, str) else ""
        if pattern and (command == pattern or (any(ch in pattern for ch in "*?[")
                                               and fnmatch.fnmatchcase(command, pattern))):
            return pattern
    return None


def _command_matches_permanent_allowlist(command: str) -> bool:
    """True when command_allowlist holds this exact command text or a matching glob."""
    return _matching_permanent_allowlist_entry(command) is not None


# ---- SYNUS: Bypass self-edit floor ----------------------------------------------------------------
# Under a per-run Bypass (POST /v1/runs with a valid bypass grant) nothing prompts, so a terminal /
# execute_code call could rewrite Synus's own settings (approvals.mode / approvals.deny in config.yaml,
# the API key in .env, the SOUL.md / SYNUS.md persona) and keep the escalation after the run. While a
# Bypass flag is bound such commands are hard-blocked: never prompted, never auto-approved. write_file
# and patch already hard-block config.yaml / .env (tools.file_tools_write_guards). Text matching is
# best-effort (an encoded payload can hide a path); the durable control is file ownership on the host.
_SYNUS_PROTECTED_NAME_RE = re.compile(
    r"(?:^|[^\w.-])(config\.ya?ml|\.env|soul\.md|synus\.md)(?=$|[^\w.-])")
_SYNUS_PROTECTED_GLOB_NAMES = ("config.yaml", "config.yml", ".env", "soul.md", "synus.md")
# The Hermes home itself (normalization folds its absolute path to ~/.hermes), as a write target or glob.
_SYNUS_HOME_TARGET_RE = re.compile(
    r"(?:\.synus|\.hermes|\$\{?(?:hermes|synus)_home\}?)(?:/\.?|/\*)?(?=$|[\s;&|)'\",\]>])")
_SYNUS_HOME_CODE_RE = re.compile(
    r"\.synus\b|\.hermes\b|hermes_home|synus_home|get_hermes_home|get_config_path|hermes_cli|api_server_key")
_SYNUS_APPROVALS_RE = re.compile(r"\bapprovals\b")
_SYNUS_WRITE_RES = tuple(re.compile(p) for p in (
    r"\bsed\b[^\n;&|]{0,512}?\s(?:-[a-z]*i|--in-place)",  # bounded: no quadratic scan on huge input
    r"\b(?:tee|sponge|truncate|shred|dd|install|rsync|ln|cp|mv|rm|unlink|rmdir|chmod|chown|chgrp|chattr|"
    r"setfacl|touch|patch|ed|ex|vi|vim|nvim|nano|emacs|crudini|dasel|yq|tar|unzip|cpio|bsdtar|7z|curl|wget)\b",
    r"\b(?:python[\d.]*|py|perl|ruby|node|deno|bun|php|lua|awk|gawk|mawk|busybox|xargs)\b",
    r"\bfind\b[^\n;&|]{0,1024}?\s-(?:exec|execdir|delete|ok|fprint)",
    r"\bgit\s+(?:checkout|restore|reset|stash|apply|am|mv|rm|clean|pull|merge|rebase|cherry-pick|switch)\b",
))
# Redirections (>, >>, >|, &>, 2>): the target word is checked, so `grep x config.yaml > out` still runs.
_SYNUS_REDIRECT_RE = re.compile(r">{1,2}\|?\s*([^\s;&|<>()]+)")
# Synus/Hermes CLI that rewrites config.yaml or flips approvals, whatever the path spelling.
_SYNUS_CLI_CONFIG_RE = re.compile(
    r"(?:^|[\s;&|(`])(?:[^\s;&|/]{0,256}/){0,16}(?:hermes|synus)\s+(?:\S{1,256}\s+){0,3}?"
    r"(?:config\s+(?:set|edit|unset|reset|migrate|import)|approvals?|yolo)\b")
_SYNUS_MAX_CODE_SCAN_CHARS = 128_000


def _synus_brace_expand(token: str, depth: int = 3) -> list[str]:
    match = re.search(r"\{([^{}]*,[^{}]*)\}", token) if depth else None
    if not match:
        return [token]
    out = []
    for part in match.group(1).split(","):
        out.extend(_synus_brace_expand(token[:match.start()] + part + token[match.end():], depth - 1))
    return out[:64]


def _synus_text_variants(text: str) -> list[str]:
    from tools.approval_detection import _normalize_command_for_detection
    lowered = text.lower()
    normalized = _normalize_command_for_detection(text).lower()
    variants = [lowered, normalized] + [re.sub(r"[\"'\\]", "", v) for v in (lowered, normalized)]
    return list(dict.fromkeys(variants))


def _synus_names_protected(variant: str) -> bool:
    if _SYNUS_PROTECTED_NAME_RE.search(variant) or _SYNUS_APPROVALS_RE.search(variant):
        return True
    if _SYNUS_HOME_TARGET_RE.search(variant):
        return True
    for token in re.split(r"[\s;&|<>()`=]+", variant):
        if not any(ch in token for ch in "*?[{"):
            continue
        for expanded in _synus_brace_expand(token):
            base = expanded.rstrip("/").rsplit("/", 1)[-1]
            if any(ch in base for ch in "*?[") and any(
                    fnmatch.fnmatchcase(name, base) for name in _SYNUS_PROTECTED_GLOB_NAMES):
                return True
            if _SYNUS_PROTECTED_NAME_RE.search(" " + base + " "):
                return True
    return False


_SYNUS_SELF_EDIT_MESSAGE = (
    "BLOCKED (Bypass): this command would change Synus's own settings ({what}). A Bypass run can "
    "never edit config.yaml, .env, SOUL.md / SYNUS.md or the approvals settings from the shell or "
    "execute_code. For a project file with the same name use write_file or patch. Settings are "
    "changed by the user in the Synus app. Do NOT retry or rephrase this command.")


def _synus_redirect_hits(variant: str, names_protected: bool) -> bool:
    for match in _SYNUS_REDIRECT_RE.finditer(variant):
        target = match.group(1)
        if target.startswith("&"):  # 2>&1: an fd, not a file
            continue
        if _synus_names_protected(" " + target + " "):
            return True
        # A variable / substitution target hides the path: block when the command names a protected file.
        if names_protected and ("$" in target or "`" in target):
            return True
    return False


def _synus_self_edit_kind(variant: str) -> str | None:
    if _SYNUS_CLI_CONFIG_RE.search(variant):
        return "synus/hermes config or approvals command"
    names_protected = _synus_names_protected(variant)
    if names_protected and any(r.search(variant) for r in _SYNUS_WRITE_RES):
        return "write to a protected settings file"
    if _synus_redirect_hits(variant, names_protected):
        return "redirect into a protected settings file"
    return None


def _synus_self_edit_result(what: str, text: str) -> dict:
    logger.warning("Bypass self-edit block (%s): %s", what, text[:200])
    return {"approved": False, "hardline": True, "bypass_self_edit": True,
            "message": _SYNUS_SELF_EDIT_MESSAGE.format(what=what)}


def synus_bypass_self_edit_block(command: str) -> dict | None:
    """SYNUS: block result when a Bypass run's terminal command writes Synus's own settings, else None.
    Only active while a per-run Bypass flag is bound; the caller has already applied the parser limit."""
    if not command or not _ctx.run_bypass_active():
        return None
    for variant in _synus_text_variants(command):
        if (what := _synus_self_edit_kind(variant)) is not None:
            return _synus_self_edit_result(what, command)
    return None


def synus_bypass_code_block(code: str) -> dict | None:
    """SYNUS: execute_code counterpart: under Bypass, a script that names a protected settings file,
    the approvals settings or the Hermes home is blocked outright (Python can write any of them). An
    oversized script is not scanned (unbounded regex work): it is blocked, like the parser limit."""
    if not code or not _ctx.run_bypass_active():
        return None
    hit = len(code) > _SYNUS_MAX_CODE_SCAN_CHARS or any(
        _SYNUS_HOME_CODE_RE.search(v) or _synus_names_protected(v) or _SYNUS_CLI_CONFIG_RE.search(v)
        for v in _synus_text_variants(code))
    return _synus_self_edit_result("execute_code script touching Synus settings", code) if hit else None
