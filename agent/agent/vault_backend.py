"""SYNUS: vault backends behind one interface.

``SynusBrokerBackend`` talks to the server's ``synus-vaultd`` over its Unix socket (frozen protocol:
docs/specs/PVAULT-NODE.md section 2: 4-byte big-endian length + UTF-8 JSON, sequential request/response).
The daemon holds every secret. ``login`` makes it log in to the site in ITS OWN headless browser (never the
agent's) and hand the resulting session cookies, for the item's allowed origins only, to the agent's browser; it
also does the HTTP calls and the session work. This client only ever sends labels, URLs and CDP coordinates, and
only ever receives labels, field names, ok flags and daemon-redacted HTTP bodies. Passwords and TOTP seeds never
leave the vault browser; the session cookies do end up in the agent's browser (it needs them to act logged in). ``exec_env`` (the one op that returns
values) is deliberately NOT implemented here: it belongs to the ``synus-secrets`` CLI.

``FernetVaultBackend`` adapts the standalone Hermes store (``agent/vault_store.py``) to the same
read-only listing shape so a machine without a Synus server keeps today's behaviour.

Errors are fixed text per daemon error code: the daemon's own message text is never passed through,
and nothing here formats an argument value into an error.
"""

from __future__ import annotations

import json
import logging
import os
import re
import socket
import struct
import threading
import uuid
from abc import ABC, abstractmethod
from typing import Any, Callable, Optional

logger = logging.getLogger(__name__)

DEFAULT_SOCKET_PATH = "/run/synus/vault.sock"
SOCKET_ENV = "SYNUS_VAULT_SOCK"
MAX_FRAME_BYTES = 8 * 1024 * 1024
CONNECT_TIMEOUT_S = 3.0
OP_TIMEOUT_S = 20.0

# {{vault:<label>.<field>}}: label is anything but "}", field is the text after the LAST dot.
PLACEHOLDER_RE = re.compile(r"\{\{\s*vault:([^}]+)\}\}", re.IGNORECASE)

_SAFE_MESSAGES = {
    "bad_request": "vault request was rejected",
    "sig_required": "vault request was rejected: it was not signed by the owner's browser",
    "sig_invalid": "vault request was rejected: the owner's signature did not verify",
    "sig_stale": "vault request was rejected: the signed request expired",
    "replay": "vault request was rejected: it was already used",
    "grant_unsigned": "this saved item was not signed by the owner's browser; ask the user to reopen their vault",
    "grant_sig_invalid": "this saved item's signature did not verify; ask the user to reopen their vault",
    "trust_unconfirmed": "this server's vault is not trusted yet; ask the user to click 'Trust this server's vault' in Settings > Servers",
    "trust_fp_mismatch": "this server's vault was set up for a different vault key; ask the user to repair the server",
    "fp_mismatch": "vault fingerprint mismatch; ask the user to repair the server",
    "unauthorized_peer": "vault unavailable",
    "not_found": "no saved item with that label",
    "ambiguous_label": "more than one saved item matches; use the item handle from list",
    "origin_mismatch": "origin mismatch: this page is not the site the login was saved for",
    "host_not_allowed": "this host is not allowed for that saved secret",
    "field_not_found": "that field was not found on the page or in the saved item",
    "no_target": "vault could not reach the browser page",
    "cdp_error": "vault could not drive the browser page",
    "approval_required": "approval required",
    "approval_invalid": "approval invalid",
    "exec_unavailable": "the vault cannot run commands on this server",
    "no_browser": "this server's vault has no browser of its own installed, so it cannot log in for you; ask the user to log in by hand",
    "login_failed": "the vault could not log in (wrong or changed password, a captcha, or an approval on the user's device); ask the user",
    "second_factor_required": "the site asks for a verification code the vault does not have; ask the user to finish the login",
    "unsafe_field": "the site's login form did not pass the vault's safety checks, so nothing was typed; ask the user to log in by hand",
    "navigation_failed": "the vault's browser could not open the login page",
    "cdp_not_agent_browser": "the vault could not confirm that the debugging port is your own browser, so it did not hand over the session",
    "rate_limited": "vault is rate limited, wait a minute",
    "too_large": "request or response too large",
    "timeout": "vault timed out",
    "roster_required": "the user has not linked this server's vault yet",
    "roster_invalid": "this server's vault link is invalid, ask the user to re-link it",
    "roster_rollback": "this server's vault link is out of date, ask the user to re-link it",
    "roster_mismatch": "this server is not part of the user's vault link yet",
    "trust_conflict": "this server's vault is linked to a different account, ask the user to reset it",
    "user_mismatch": "this server's vault belongs to a different account",
    "version_stale": "vault item is out of date",
    "ik_open_failed": "vault item could not be opened",
    "ct_open_failed": "vault item could not be opened",
    "payload_invalid": "vault item is not valid",
    "storage_error": "vault storage error",
    "vaultd_unavailable": "vault unavailable",
    "site_owned_elsewhere": "this site only allows one login at a time and another of the user's servers owns it; hand that part to the owning server with synus-delegate --target <server id>",
    "internal": "vault unavailable",
}

_OWNER_CLEAN_RE = re.compile(r"[^\w .\-]")


def site_owned_message(owner: str, owner_id: str = "") -> str:
    """Model-facing text for ``site_owned_elsewhere``: names the owning server and the way to reach it."""
    name = _OWNER_CLEAN_RE.sub("", owner or "").strip()[:60]
    sid = _OWNER_CLEAN_RE.sub("", owner_id or "").strip()[:64]
    if not name:
        return _SAFE_MESSAGES["site_owned_elsewhere"]
    target = sid or name
    return (f"this site only allows one login at a time and it is used from server {name}. Do not log in here: hand "
            f"this part of the task to that server with `synus-delegate --target {target} \"<self-contained goal>\"` "
            f"(cloud agent: run_on_server with server \"{name}\"), then continue with its result")


class VaultBackendError(Exception):
    """A vault failure that is safe to show the model: fixed text, never a secret or an argument."""

    def __init__(self, code: str, message: str = ""):
        self.code = code
        self.owner = ""
        self.message = message or _SAFE_MESSAGES.get(code) or "vault unavailable"
        super().__init__(self.message)


class VaultUnavailable(VaultBackendError):
    def __init__(self, message: str = "vault unavailable"):
        super().__init__("unavailable", message)


class VaultUnsupported(VaultBackendError):
    def __init__(self, message: str = "not supported by this vault"):
        super().__init__("unsupported", message)


# ---------------------------------------------------------------------------
# Interface
# ---------------------------------------------------------------------------

class VaultBackend(ABC):
    """What the browser/http tools need from a vault. Nothing here returns a secret value."""

    name: str = ""
    is_broker: bool = False

    @abstractmethod
    def list_items(self, type: Optional[str] = None) -> list[dict[str, Any]]:
        """Items as ``{item_id, type, label, fields, origins, allowed_hosts, node_pending, has_session}``."""

    def login(self, item: str, cdp_url: str, target_id: str, start_url: Optional[str] = None) -> dict[str, Any]:
        """Log in to the site in the VAULT's own browser, then hand the session cookies to this agent's browser
        (``cdp_url`` / ``target_id``). The password and TOTP seed never reach the agent or its browser."""
        raise VaultUnsupported()

    def fill(self, item: str, cdp_url: str, target_id: str, fields: list[dict[str, Any]],
             submit: Optional[str] = None) -> dict[str, Any]:
        """Old op name, kept for older agents: the daemon now runs ``login`` (fields/selectors are ignored)."""
        raise VaultUnsupported()

    def totp_fill(self, item: str, cdp_url: str, target_id: str, selector: str,
                  submit: Optional[str] = None) -> dict[str, Any]:
        raise VaultUnsupported()

    def http(self, request: dict[str, Any]) -> dict[str, Any]:
        raise VaultUnsupported()

    def save_login(self, origin: str, username: str, password: str, label: str = "", *, replaces: str = "",
                   signup: bool = False, notes: str = "") -> dict[str, Any]:
        raise VaultUnsupported()

    def session_capture(self, cdp_url: str, target_id: str, origin: str, item: str = "") -> dict[str, Any]:
        raise VaultUnsupported()

    def session_apply(self, cdp_url: str, target_id: str, origin: str, item: str = "") -> dict[str, Any]:
        raise VaultUnsupported()

    def session_status(self, origin: Optional[str] = None) -> dict[str, Any]:
        raise VaultUnsupported()


# ---------------------------------------------------------------------------
# Socket transport
# ---------------------------------------------------------------------------

def broker_socket_path() -> str:
    """The configured socket path (env override, else the install default)."""
    return (os.environ.get(SOCKET_ENV) or "").strip() or DEFAULT_SOCKET_PATH


def broker_configured() -> bool:
    """True on a Synus server: the env names a socket, or the default socket exists. Never raises."""
    try:
        if (os.environ.get(SOCKET_ENV) or "").strip():
            return True
        return os.path.exists(DEFAULT_SOCKET_PATH)
    except OSError:
        return False


def _unix_connect(path: str, timeout: float) -> socket.socket:
    if not hasattr(socket, "AF_UNIX"):
        raise VaultUnavailable()
    sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    sock.settimeout(timeout)
    try:
        sock.connect(path)
    except OSError:
        sock.close()
        raise VaultUnavailable() from None
    return sock


def _recv_exact(sock: socket.socket, n: int) -> bytes:
    chunks, remaining = [], n
    while remaining:
        chunk = sock.recv(min(remaining, 65536))
        if not chunk:
            raise VaultUnavailable()
        chunks.append(chunk)
        remaining -= len(chunk)
    return b"".join(chunks)


class SynusBrokerBackend(VaultBackend):
    """Client for ``synus-vaultd``. One short connection per op (the daemon allows idle reuse, but a
    fresh connection per op keeps this stateless across the agent's many threads)."""

    name = "synus"
    is_broker = True

    def __init__(self, path: Optional[str] = None, *,
                 connector: Optional[Callable[[float], socket.socket]] = None,
                 connect_timeout: float = CONNECT_TIMEOUT_S, op_timeout: float = OP_TIMEOUT_S):
        self._path = path or broker_socket_path()
        self._connector = connector  # tests/other platforms: any callable returning a connected socket
        self._connect_timeout = connect_timeout
        self._op_timeout = op_timeout
        self._lock = threading.Lock()

    # -- wire ---------------------------------------------------------------

    def _connect(self) -> socket.socket:
        if self._connector is not None:
            try:
                return self._connector(self._connect_timeout)
            except VaultBackendError:
                raise
            except OSError:
                raise VaultUnavailable() from None
        return _unix_connect(self._path, self._connect_timeout)

    def call(self, op: str, args: Optional[dict[str, Any]] = None, *, timeout: Optional[float] = None) -> dict[str, Any]:
        """One request/response. Returns ``result`` or raises ``VaultBackendError`` with fixed text."""
        req_id = uuid.uuid4().hex[:16]
        payload = json.dumps({"v": 1, "id": req_id, "op": op, "args": args or {}}, separators=(",", ":")).encode("utf-8")
        if len(payload) > MAX_FRAME_BYTES:
            raise VaultBackendError("too_large")
        sock = self._connect()
        try:
            sock.settimeout(timeout or self._op_timeout)
            sock.sendall(struct.pack(">I", len(payload)) + payload)
            (length,) = struct.unpack(">I", _recv_exact(sock, 4))
            if length > MAX_FRAME_BYTES:
                raise VaultBackendError("too_large")
            raw = _recv_exact(sock, length)
        except socket.timeout:
            raise VaultBackendError("timeout") from None
        except VaultBackendError:
            raise
        except (OSError, struct.error):
            raise VaultUnavailable() from None
        finally:
            try:
                sock.close()
            except OSError:
                pass
        try:
            resp = json.loads(raw.decode("utf-8"))
        except (ValueError, UnicodeDecodeError):
            raise VaultUnavailable() from None
        if not isinstance(resp, dict) or resp.get("id") != req_id:
            raise VaultUnavailable()
        if resp.get("ok"):
            result = resp.get("result")
            return result if isinstance(result, dict) else {}
        err = resp.get("error")
        code = str(err.get("code") or "internal") if isinstance(err, dict) else "internal"
        if code == "site_owned_elsewhere":
            data = err.get("data") if isinstance(err, dict) and isinstance(err.get("data"), dict) else {}
            owner = str(data.get("owner") or "")
            exc = VaultBackendError(code, site_owned_message(owner, str(data.get("owner_id") or "")))
            exc.owner = _OWNER_CLEAN_RE.sub("", owner).strip()[:60]
            raise exc
        raise VaultBackendError(code if code in _SAFE_MESSAGES else "internal")

    # -- ops ----------------------------------------------------------------

    def status(self) -> dict[str, Any]:
        return self.call("status")

    def list_items(self, type: Optional[str] = None) -> list[dict[str, Any]]:
        result = self.call("list", {"type": type} if type else {})
        items = result.get("items")
        return [i for i in items if isinstance(i, dict)] if isinstance(items, list) else []

    def login(self, item, cdp_url, target_id, start_url=None):
        args: dict[str, Any] = {"item": item, "cdp_url": cdp_url, "target_id": target_id}
        if start_url:
            args["start_url"] = start_url
        # A login starts a browser, loads the site and may wait for a second step: well beyond a normal op.
        return self.call("login", args, timeout=100.0)

    def fill(self, item, cdp_url, target_id, fields, submit=None):
        return self.call("fill", {"item": item, "cdp_url": cdp_url, "target_id": target_id,
                                  "fields": fields, "submit": submit}, timeout=100.0)

    def totp_fill(self, item, cdp_url, target_id, selector, submit=None):
        args: dict[str, Any] = {"item": item, "cdp_url": cdp_url, "target_id": target_id, "selector": selector}
        if submit:
            args["submit"] = submit
        return self.call("totp_fill", args, timeout=100.0)

    def http(self, request: dict[str, Any]) -> dict[str, Any]:
        wait = float(request.get("timeout_ms") or 15000) / 1000.0 + 5.0
        return self.call("http", request, timeout=wait)

    def save_login(self, origin, username, password, label="", *, replaces="", signup=False, notes=""):
        args = {"origin": origin, "username": username, "password": password}
        if label:
            args["label"] = label
        for key, value in (("replaces", replaces), ("notes", notes)):
            if value:
                args[key] = value
        if signup:
            args["signup"] = True  # vaultd mints the secret signup id and returns it
        return self.call("save_login", args)

    def session_capture(self, cdp_url, target_id, origin, item=""):
        # item = the login item the session belongs to (per-account sessions); "" = legacy per-site record
        args = {"cdp_url": cdp_url, "target_id": target_id, "origin": origin}
        if item:
            args["item"] = item
        return self.call("session_capture", args)

    def session_apply(self, cdp_url, target_id, origin, item=""):
        args = {"cdp_url": cdp_url, "target_id": target_id, "origin": origin}
        if item:
            args["item"] = item
        return self.call("session_apply", args)

    def session_status(self, origin=None):
        return self.call("session_status", {"origin": origin} if origin else {})


class BrokerVaultStore:
    """``VaultStore``-shaped read view of the daemon so ``get_vault_store()`` callers (listing, the vault
    CLI) keep working on a Synus server. Metadata only: no value ever crosses this class."""

    def __init__(self, broker: SynusBrokerBackend):
        self._broker = broker

    def list_items(self):
        from agent.vault_store import VaultItemMeta

        out = []
        for it in self._broker.list_items():
            origins = tuple(str(o) for o in (it.get("origins") or []))
            out.append(VaultItemMeta(
                id=str(it.get("item_id", "")), kind=str(it.get("type", "")), label=str(it.get("label", "")),
                origin=origins[0] if origins else None, created_at="",
                has_otp="totp" in (it.get("fields") or []), allowed_origins=origins))
        return out

    def get_meta(self, item_id: str):
        return next((m for m in self.list_items() if m.id == item_id), None)

    def has_items(self) -> bool:
        try:
            return bool(self._broker.list_items())
        except VaultBackendError:
            return False

    def add_item(self, kind, label, secret, origin=None):
        from agent.vault_store import VaultError, VaultItemMeta

        if kind != "login" or not origin:
            raise VaultError("this server's vault saves logins through the Synus app")
        try:
            res = self._broker.save_login(origin, str(secret.get("identifier") or ""),
                                          str(secret.get("password") or ""), label)
        except VaultBackendError as exc:
            raise VaultError(exc.message) from None
        return VaultItemMeta(id=str(res.get("pending_id", "")), kind="login", label=label, origin=origin, created_at="")

    def remove_item(self, item_id: str) -> bool:
        from agent.vault_store import VaultError
        raise VaultError("remove items from the Synus app")

    def resolve_secret(self, item_id: str):
        from agent.vault_store import VaultError
        raise VaultError("secrets are held by the vault daemon and never read by the agent")


class FernetVaultBackend(VaultBackend):
    """The standalone Hermes store seen through the backend interface (listing only: filling stays
    in ``tools/browser_vault_tool.py`` exactly as before)."""

    name = "fernet"

    def __init__(self, store=None):
        self._store = store

    def list_items(self, type: Optional[str] = None) -> list[dict[str, Any]]:
        from agent.vault_store import VaultStore
        store = self._store or VaultStore()
        out = []
        for m in store.list_items():
            if type and m.kind != type:
                continue
            fields = ["username", "password"] + (["totp"] if m.has_otp else [])
            out.append({"item_id": m.id, "type": m.kind, "label": m.label, "fields": fields,
                        "origins": [m.origin] if m.origin else [], "allowed_hosts": [],
                        "node_pending": False, "has_session": False})
        return out


# ---------------------------------------------------------------------------
# Selection
# ---------------------------------------------------------------------------

_broker: Optional[SynusBrokerBackend] = None
_broker_key: Optional[str] = None


def get_broker() -> Optional[SynusBrokerBackend]:
    """The broker client when this is a Synus server, else None (standalone Hermes)."""
    global _broker, _broker_key
    if not broker_configured():
        return None
    key = broker_socket_path()
    if _broker is None or _broker_key != key:
        _broker, _broker_key = SynusBrokerBackend(key), key
    return _broker


def get_backend() -> VaultBackend:
    return get_broker() or FernetVaultBackend()


# ---------------------------------------------------------------------------
# Placeholders
# ---------------------------------------------------------------------------

def has_placeholder(*texts: Any) -> bool:
    return any(isinstance(t, str) and PLACEHOLDER_RE.search(t) for t in texts)


def placeholder_refs(text: str) -> list[str]:
    """``label.field`` strings referenced in ``text`` (names only)."""
    return [m.group(1).strip() for m in PLACEHOLDER_RE.finditer(text or "")]


TERMINAL_PLACEHOLDER_REFUSAL = (
    "Refused: the command contains a {{vault:label.field}} placeholder, and secrets are never written into "
    "commands. Run it through the vault instead: `synus-secrets run --label \"<label>\" -- <command>`; the "
    "secret reaches only that command's environment (see `synus-secrets list` for labels and variable names) "
    "and is masked in its output. For an HTTPS API call use web_extract with the placeholder in the URL, or "
    "the vault's http call."
)


def http_with_placeholders(method: str, url: str, headers: Optional[dict] = None, body: Optional[str] = None,
                           *, timeout_ms: int = 15000, max_response_bytes: int = 1048576) -> dict[str, Any]:
    """Send one HTTPS request through the broker; placeholders expand inside the daemon only. Returns the
    daemon's (already secret-masked) answer; raises VaultBackendError (fixed text) on failure."""
    broker = get_broker()
    if broker is None:
        raise VaultUnavailable("vault placeholders need the Synus server vault, which is not available here")
    req: dict[str, Any] = {"method": method.upper(), "url": url, "headers": dict(headers or {}),
                           "timeout_ms": min(max(int(timeout_ms), 1000), 30000),
                           "max_response_bytes": min(int(max_response_bytes), 1048576),
                           "follow_redirects": False}
    if body is not None:
        req["body"] = body
    return broker.http(req)


def web_extract_with_placeholders(urls: list) -> Optional[str]:
    """``web_extract`` for URLs carrying ``{{vault:label.field}}``: GET each through the broker (the daemon
    expands the placeholder, checks the host allowlist and masks the secret in the response). Returns the
    tool's JSON string, or None when no URL has a placeholder (caller proceeds normally). Blocking."""
    if not any(isinstance(u, str) and has_placeholder(u) for u in urls):
        return None
    results = []
    for url in urls:
        entry: dict[str, Any] = {"url": url, "title": "", "content": "", "error": None}
        if not isinstance(url, str) or not has_placeholder(url):
            entry["error"] = "Fetch URLs without vault placeholders in a separate web_extract call."
        else:
            try:
                res = http_with_placeholders("GET", url)
                body = res.get("body")
                entry["content"] = body if isinstance(body, str) else ""
                if int(res.get("status") or 0) >= 400:
                    entry["error"] = f"HTTP {int(res['status'])}"
            except VaultBackendError as exc:
                entry["error"] = exc.message
        # the placeholder text itself is not a secret, but never echo anything after the label
        results.append(entry)
    return json.dumps({"results": results}, ensure_ascii=False)
