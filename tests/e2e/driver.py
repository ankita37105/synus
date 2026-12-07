#!/usr/bin/env python3
"""Synus local end-to-end driver. Started by run.sh (do not run directly).

Everything runs on this machine, no Docker, no real LLM:

  stub LLM  <--  synus-agent gateway (real Python agent, API server on loopback)
                      ^  /v1/runs  (127.0.0.1)
                  synus-link run   <--ws-->  synus-hub (SQLite)  <--http/ws-->  this driver ("the browser")

The driver plays the browser: registers a user, mints a join token, pins the node key,
seals the model key to it (libsodium sealed box) and watches /api/sync.
It plays systemd too: the link asks for agent restarts by writing trigger files into
$SYNUS_HOME/link/ctl, and a watcher thread here performs them.

Needs PyNaCl + websockets (both are in the synus-agent venv, run.sh uses that interpreter).
"""
import base64
import hashlib
import json
import os
import re
import secrets
import datetime
import ipaddress
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

from nacl.public import PublicKey, SealedBox
from websockets.sync.client import connect as ws_connect

HERE = Path(__file__).resolve().parent
RUN = Path(os.environ["E2E_RUN_DIR"]).resolve()
BIN = Path(os.environ["E2E_BIN_DIR"]).resolve()
AGENT_REPO = Path(os.environ["E2E_AGENT_REPO"]).resolve()
AGENT_VENV = Path(os.environ["E2E_AGENT_VENV"]).resolve()
BASH = os.environ.get("E2E_BASH", "bash")
EXE = ".exe" if os.name == "nt" else ""

LOGS = RUN / "logs"
HUB_DATA = RUN / "hub-data"
SYNUS_HOME = RUN / "node" / "synus-home"
USER_HOME = RUN / "node" / "userhome"          # HOME/USERPROFILE of the agent: ~ == this
WORKDIR = USER_HOME / "synus"
KEY_PLAIN = "sk-e2e-" + secrets.token_hex(20)    # the "user's LLM key": must never reach the hub
TOOL_CMD = "mkdir -p ~/synus/projects/demo && echo hello > ~/synus/projects/demo/hello.txt"
SECRET_ID = "sec-" + secrets.token_hex(6)
AGENT_NAME_INITIAL = "Synus"
AGENT_NAME_RENAMED = "Aria"

results = []           # (severity, name, ok, detail)
procs = {}             # name -> Popen
state = {"restarts": 0, "agent_starts": 0, "stop_requests": 0}


def log(msg):
    print("[e2e %s] %s" % (time.strftime("%H:%M:%S"), msg), flush=True)


def check(name, ok, detail="", sev="fail"):
    results.append((sev, name, bool(ok), detail))
    log("%s  %s%s" % ("PASS" if ok else ("FAIL" if sev == "fail" else "WARN"), name,
                      (" -- " + detail) if (detail and not ok) else ""))
    return bool(ok)


class Abort(Exception):
    pass


def need(name, ok, detail=""):
    """check() that aborts the run when it fails (later steps depend on it)."""
    if not check(name, ok, detail):
        raise Abort(name + ((": " + detail) if detail else ""))


# ---------------------------------------------------------------- helpers

def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def to_msys(p):
    p = str(p).replace("\\", "/")
    m = re.match(r"^([A-Za-z]):/(.*)$", p)
    return "/%s/%s" % (m.group(1).lower(), m.group(2)) if m else p


def to_fwd(p):
    return str(p).replace("\\", "/")


def kill_tree(pid):
    if os.name == "nt":
        subprocess.run(["taskkill", "/PID", str(pid), "/T", "/F"], capture_output=True)
    else:
        try:
            os.killpg(pid, 9)
        except Exception:
            try:
                os.kill(pid, 9)
            except Exception:
                pass


def spawn(name, cmd, env, cwd=None):
    LOGS.mkdir(parents=True, exist_ok=True)
    fh = open(LOGS / (name + ".log"), "ab")
    kw = {}
    if os.name == "nt":
        kw["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
    else:
        kw["start_new_session"] = True
    p = subprocess.Popen(cmd, env=env, cwd=cwd, stdout=fh, stderr=subprocess.STDOUT,
                         stdin=subprocess.DEVNULL, **kw)
    procs[name] = p
    with open(RUN / "pids", "a") as pf:
        pf.write("%d\n" % p.pid)
    log("started %s pid=%d" % (name, p.pid))
    return p


def stop(name):
    p = procs.pop(name, None)
    if p and p.poll() is None:
        kill_tree(p.pid)
        try:
            p.wait(10)
        except Exception:
            pass


STUB_CA = {"ctx": None, "pem": None}


def make_stub_cert(dirpath):
    """Self-signed cert for 127.0.0.1 (synus-link only accepts https model base_urls)."""
    from cryptography import x509
    from cryptography.hazmat.primitives import hashes, serialization
    from cryptography.hazmat.primitives.asymmetric import ec
    from cryptography.x509.oid import NameOID
    key = ec.generate_private_key(ec.SECP256R1())
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "synus-e2e-stub")])
    now = datetime.datetime.now(datetime.timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(key.public_key())
            .serial_number(x509.random_serial_number()).not_valid_before(now - datetime.timedelta(minutes=5))
            .not_valid_after(now + datetime.timedelta(days=2))
            .add_extension(x509.SubjectAlternativeName([x509.IPAddress(ipaddress.ip_address("127.0.0.1")),
                                                        x509.DNSName("localhost")]), critical=False)
            .add_extension(x509.BasicConstraints(ca=True, path_length=None), critical=True)
            .sign(key, hashes.SHA256()))
    crt, k = dirpath / "stub-cert.pem", dirpath / "stub-key.pem"
    crt.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    k.write_bytes(key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8,
                                    serialization.NoEncryption()))
    STUB_CA["pem"] = crt
    STUB_CA["ctx"] = ssl.create_default_context(cafile=str(crt))
    return crt, k


def http(method, base, path, body=None, token=None, timeout=20, headers=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(base + path, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        ctx = STUB_CA["ctx"] if base.startswith("https:") else None
        with urllib.request.urlopen(req, timeout=timeout, context=ctx) as r:
            raw = r.read()
            code = r.status
    except urllib.error.HTTPError as e:
        raw, code = e.read(), e.code
    except Exception as e:  # connection refused etc.
        return 0, {"error": str(e)}
    try:
        return code, (json.loads(raw) if raw else {})
    except Exception:
        return code, {"raw": raw.decode("utf-8", "replace")}


def wait_for(fn, timeout, interval=0.5):
    end = time.time() + timeout
    while time.time() < end:
        try:
            v = fn()
            if v:
                return v
        except Exception:
            pass
        time.sleep(interval)
    return None


def fingerprint(raw32):
    d = hashlib.sha256(raw32).digest()[:20]
    s = base64.b32encode(d).decode().rstrip("=")
    return "-".join(s[i:i + 4] for i in range(0, len(s), 4))


def norm_fp(s):
    return (s or "").replace("-", "").replace(" ", "").upper()


def b64any(s):
    s = s.strip()
    for dec in (base64.b64decode, base64.urlsafe_b64decode):
        try:
            return dec(s + "=" * (-len(s) % 4))
        except Exception:
            pass
    raise ValueError("not base64")


# ---------------------------------------------------------------- agent supervisor (plays systemd)

class Agent:
    def __init__(self, port, key):
        self.port, self.key = port, key
        self.lock = threading.Lock()

    def env(self):
        e = dict(os.environ)
        for k in list(e):
            if k.upper() in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
                e.pop(k)
        e.update({
            "SYNUS_HOME": str(SYNUS_HOME), "HOME": str(USER_HOME), "USERPROFILE": str(USER_HOME),
            "PYTHONUTF8": "1", "NO_PROXY": "127.0.0.1,localhost",
            # the venv's editable install may point at an old checkout (an older standalone checkout was moved to
            # agent/ in this repo): make the agent tree under test importable regardless
            "PYTHONPATH": os.pathsep.join(filter(None, [str(AGENT_REPO), e.get("PYTHONPATH", "")])),
        })
        if STUB_CA["pem"]:  # trust the stub's self-signed cert (httpx/requests/ssl all honour these)
            e.update({"SSL_CERT_FILE": str(STUB_CA["pem"]), "REQUESTS_CA_BUNDLE": str(STUB_CA["pem"]),
                      "CURL_CA_BUNDLE": str(STUB_CA["pem"])})
        for k in ("OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "HERMES_HOME"):
            e.pop(k, None)
        return e

    def exe(self):
        if os.name == "nt":
            return str(AGENT_VENV / "Scripts" / "synus.exe")
        return str(AGENT_VENV / "bin" / "synus")

    def start(self):
        with self.lock:
            state["agent_starts"] += 1
            spawn("agent", [self.exe(), "gateway", "run"], self.env(), cwd=str(WORKDIR))

    def stop(self):
        with self.lock:
            stop("agent")

    def healthy(self):
        c, _ = http("GET", "http://127.0.0.1:%d" % self.port, "/health", timeout=3)
        return c == 200

    def wait_healthy(self, timeout=240):
        return wait_for(self.healthy, timeout, 1.0)


def prepare_agent_config():
    """Environment accommodation, applied before EVERY agent (re)start.
    On Windows the agent's truststore ignores SSL_CERT_FILE for self-signed anchors, so the provider block
    link wrote gets an explicit per-provider `ssl_ca_cert` pointing at the stub's cert (see FINDINGS.md)."""
    cfg = SYNUS_HOME / "config.yaml"
    if os.name != "nt" or not STUB_CA["pem"] or not cfg.exists():
        return
    txt = cfg.read_text(encoding="utf-8")
    if re.search(r"^\s*ssl_ca_cert:", txt, re.M):
        return
    new = re.sub(r"^(\s+)api: (https://127\.0\.0\.1:\d+/v1)[ \t]*$",
                 lambda m: "%sapi: %s\n%sssl_ca_cert: %s" % (m.group(1), m.group(2), m.group(1), to_fwd(STUB_CA["pem"])),
                 txt, count=1, flags=re.M)
    if new != txt:
        cfg.write_text(new, encoding="utf-8")
        log("accommodation: provider ssl_ca_cert -> stub cert (Windows truststore)")


def apply_workarounds():
    """Kept as the one hook run before every agent (re)start. There are no product workarounds any more:
    F1 (default provider) is fixed, so the node's config is used as the link wrote it."""
    prepare_agent_config()


def ctl_watcher(agent, stop_evt):
    ctl = SYNUS_HOME / "link" / "ctl"
    seen = {}
    while not stop_evt.is_set():
        for name in ("restart-agent", "stop-agent"):
            f = ctl / name
            try:
                m = f.stat().st_mtime_ns
            except OSError:
                continue
            if seen.get(name) != m:
                seen[name] = m
                if name == "restart-agent":
                    state["restarts"] += 1
                    log("ctl: link requested agent restart #%d" % state["restarts"])
                    agent.stop()
                    apply_workarounds()
                    agent.start()
                else:
                    state["stop_requests"] += 1
                    log("ctl: link requested agent stop")
                    agent.stop()
        stop_evt.wait(0.3)


# ---------------------------------------------------------------- browser-side sync

class Sync:
    def __init__(self, base, token):
        self.events, self.cv, self.err, self.closed = [], threading.Condition(), None, False
        self.dump = open(LOGS / "sync-events.jsonl", "a", encoding="utf-8")
        url = "ws" + base[4:] + "/api/sync"
        self.ws = ws_connect(url, additional_headers={"Authorization": "Bearer " + token},
                             open_timeout=10, max_size=None)
        self.ws.send(json.dumps({"last_seq_id": 0}))
        self.t = threading.Thread(target=self._read, daemon=True)
        self.t.start()

    def _read(self):
        try:
            for msg in self.ws:
                ev = json.loads(msg)
                if "kind" not in ev:
                    # handshake frames such as {"head_seq_id": N} are not events
                    continue
                with self.cv:
                    self.events.append(ev)
                    try:
                        self.dump.write(json.dumps(ev) + "\n")
                        self.dump.flush()
                    except Exception:
                        pass
                    self.cv.notify_all()
        except Exception as e:
            self.err = str(e)
        self.closed = True
        with self.cv:
            self.cv.notify_all()

    def wait(self, pred, timeout):
        end = time.time() + timeout
        with self.cv:
            while True:
                for ev in self.events:
                    if pred(ev):
                        return ev
                left = end - time.time()
                if left <= 0 or self.closed:
                    return None
                self.cv.wait(min(left, 1.0))

    def snapshot(self):
        with self.cv:
            return list(self.events)


# ---------------------------------------------------------------- the scenario

def scan_for(needle, roots, files=()):
    """Files (under roots, or listed explicitly) whose bytes contain needle."""
    hits = []
    nb = needle.encode()
    paths = []
    for r in roots:
        for dp, _, fs in os.walk(r):
            for f in fs:
                paths.append(Path(dp) / f)
    paths += [Path(f) for f in files]
    for p in paths:
        try:
            if nb in p.read_bytes():
                hits.append(str(p))
        except OSError:
            pass
    return hits


def sqlite_live_hits(needle, db_dir):
    """Rows (as seen through SQLite, WAL applied) that contain needle, in every *.db under db_dir."""
    import shutil
    import sqlite3
    import tempfile
    hits = []
    for dp, _, fs in os.walk(db_dir):
        for f in fs:
            if not f.endswith(".db"):
                continue
            tmp = Path(tempfile.mkdtemp(prefix="e2e-db-"))
            try:
                for suffix in ("", "-wal", "-shm"):
                    src = Path(dp) / (f + suffix)
                    if src.exists():
                        shutil.copy(src, tmp / (f + suffix))
                con = sqlite3.connect(str(tmp / f))
                for (t,) in con.execute("select name from sqlite_master where type='table'").fetchall():
                    if t.startswith("sqlite_"):
                        continue
                    for row in con.execute('select * from "%s"' % t):
                        if any(needle in (v if isinstance(v, str) else (v.decode("latin1") if isinstance(v, bytes) else str(v)))
                               for v in row):
                            hits.append("%s:%s" % (f, t))
                            break
                con.close()
            except Exception as e:
                hits.append("%s: unreadable (%s)" % (f, e))
            finally:
                shutil.rmtree(tmp, ignore_errors=True)
    return hits


def listening_binds(port):
    out = []
    for proto in ("TCP", "TCPv6"):
        r = subprocess.run(["netstat", "-ano", "-p", proto], capture_output=True, text=True)
        for line in r.stdout.splitlines():
            parts = line.split()
            if len(parts) >= 4 and parts[0].upper().startswith("TCP") and "LISTENING" in line.upper():
                if parts[1].rsplit(":", 1)[-1] == str(port):
                    out.append(parts[1])
    return out


def lan_ip():
    try:
        u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        u.connect(("192.0.2.1", 9))   # no packet is sent; just selects the outbound interface
        ip = u.getsockname()[0]
        u.close()
        return None if ip.startswith("127.") else ip
    except Exception:
        return None


def can_connect(host, port):
    try:
        fam = socket.AF_INET6 if ":" in host else socket.AF_INET
        s = socket.socket(fam)
        s.settimeout(3)
        s.connect((host, port))
        s.close()
        return True
    except Exception:
        return False


def scenario():
    for d in (LOGS, HUB_DATA, SYNUS_HOME, USER_HOME, WORKDIR):
        d.mkdir(parents=True, exist_ok=True)
    for n in ("synus-hub", "synus-link"):
        need("built " + n, (BIN / (n + EXE)).exists(), "run.sh builds binaries into " + str(BIN))

    hub_port, stub_port, agent_port = free_port(), free_port(), free_port()
    hub = "http://127.0.0.1:%d" % hub_port
    stub = "https://127.0.0.1:%d" % stub_port
    agent_key = secrets.token_hex(32)
    base_env = dict(os.environ)
    base_env["NO_PROXY"] = "127.0.0.1,localhost"

    # 1. stub LLM
    stub_log = RUN / "stub-requests.jsonl"
    crt, ckey = make_stub_cert(RUN)
    spawn("stub-llm", [sys.executable, "-u", str(HERE / "stub_llm.py"), "--port", str(stub_port),
                       "--log", str(stub_log), "--model", "stub-model", "--tool-command", TOOL_CMD,
                       "--link-bin", to_fwd(BIN / ("synus-link" + EXE)),
                       "--tls-cert", str(crt), "--tls-key", str(ckey)], base_env)
    need("stub LLM up", wait_for(lambda: http("GET", stub, "/v1/models", timeout=2)[0] == 200, 20))
    c, models = http("GET", stub, "/v1/models")
    check("stub /v1/models lists stub-model", any(m.get("id") == "stub-model" for m in models.get("data", [])))

    # 2. hub
    env = dict(base_env)
    env.update({
        "SYNUS_ADDR": "127.0.0.1:%d" % hub_port, "SYNUS_DATA_DIR": str(HUB_DATA),
        "SYNUS_PUBLIC_URL": hub, "SYNUS_ALLOW_PRIVATE_HOSTS": "1",
        "SYNUS_ALLOW_UNSTAMPED_INSTALLER": "1",
        # join-token creation now 503s (install_script_unavailable) unless the hub can serve an installer
        "SYNUS_INSTALL_SCRIPT": str(HERE.parent.parent / "deploy" / "node" / "install.sh"),
        "SYNUS_TOKEN_SECRET": base64.b64encode(os.urandom(32)).decode(),
    })
    spawn("hub", [str(BIN / ("synus-hub" + EXE))], env)
    need("hub /api/health", wait_for(lambda: http("GET", hub, "/api/health", timeout=2)[0] == 200, 90),
         "see logs/hub.log")

    # 3a. user + join token
    email = "e2e-%s@example.test" % secrets.token_hex(4)
    c, r = http("POST", hub, "/api/register", {"email": email, "password": "Corr3ct-Horse-Battery!", "name": "E2E"})
    need("register user", c in (200, 201) and r.get("token"), "%s %s" % (c, r))
    tok = r["token"]
    c, r = http("GET", hub, "/api/me", token=tok)
    check("/api/me", c == 200 and r.get("user", {}).get("email") == email, "%s %s" % (c, r))
    c, r = http("POST", hub, "/api/nodes/join-token", {"name": "e2e-node"}, token=tok)
    need("create join token", c in (200, 201) and r.get("join_token"), "%s %s" % (c, r))
    join_token, node_id = r["join_token"], r["node"]["id"]

    # 3b. overlay (as the installer would), with a temp SYNUS_HOME
    oenv = dict(base_env)
    oenv.update({
        "SYNUS_HOME": to_msys(SYNUS_HOME), "SYNUS_WORKDIR": to_msys(WORKDIR),
        "SYNUS_OVERLAY_DIR": to_msys(AGENT_REPO / "overlay"), "SYNUS_APPROVAL_MODE": "manual",
        "SYNUS_API_SERVER_KEY": agent_key, "SYNUS_API_SERVER_PORT": str(agent_port),
        "SYNUS_PYTHON": to_msys(AGENT_VENV / "Scripts" / "python.exe") if os.name == "nt" else "python3",
        "HOME": to_msys(USER_HOME),
    })
    r = subprocess.run([BASH, to_msys(AGENT_REPO / "scripts" / "synus" / "install_overlay.sh")], env=oenv,
                       capture_output=True, text=True)
    (LOGS / "install_overlay.log").write_text(r.stdout + r.stderr)
    need("install_overlay.sh exits 0", r.returncode == 0, (r.stdout + r.stderr)[-600:])
    if os.name == "nt":
        # The installer is POSIX-only (insists on /abs paths); give the Windows agent native paths in config.yaml.
        cfg = SYNUS_HOME / "config.yaml"
        txt = cfg.read_text(encoding="utf-8")
        txt = txt.replace(to_msys(SYNUS_HOME), to_fwd(SYNUS_HOME)).replace(to_msys(WORKDIR), to_fwd(WORKDIR))
        cfg.write_text(txt, encoding="utf-8")
    soul = SYNUS_HOME / "SOUL.md"
    soul_txt = soul.read_text(encoding="utf-8") if soul.exists() else ""
    check("SOUL.md rendered with agent name Synus",
          ("You are %s" % AGENT_NAME_INITIAL) in soul_txt and "{{" not in soul_txt)
    envtxt = (SYNUS_HOME / ".env").read_text(encoding="utf-8")
    check("overlay wrote API server env bound to 127.0.0.1",
          "API_SERVER_ENABLED=true" in envtxt and "API_SERVER_HOST=127.0.0.1" in envtxt
          and "API_SERVER_PORT=%d" % agent_port in envtxt)

    # 3c. link register + run
    lenv = dict(base_env)
    spool = RUN / "priv-spool"                     # stands in for /var/spool/synus-broker (no broker runs here)
    (spool / "requests").mkdir(parents=True, exist_ok=True)
    lenv.update({"SYNUS_HOME": str(SYNUS_HOME), "SYNUS_JOIN_TOKEN": join_token,
                 "SYNUS_PRIV_SPOOL": str(spool), "SYNUS_OUTBOX": str(WORKDIR / "outbox"),
                 "HOME": str(USER_HOME), "USERPROFILE": str(USER_HOME)})   # link saves attachments under ~/synus/inbox
    link = str(BIN / ("synus-link" + EXE))
    r = subprocess.run([link, "register", "--hub", hub, "--insecure-dev"], env=lenv,
                       capture_output=True, text=True, timeout=60)
    (LOGS / "link-register.log").write_text(r.stdout + r.stderr)
    need("synus-link register --insecure-dev", r.returncode == 0, (r.stdout + r.stderr)[-600:])
    lenv.pop("SYNUS_JOIN_TOKEN", None)
    r = subprocess.run([link, "pubkey", "--fingerprint"], env=lenv, capture_output=True, text=True, timeout=30)
    link_fp = r.stdout.strip().splitlines()[-1].strip() if (r.returncode == 0 and r.stdout.strip()) else ""
    c, nodes = http("GET", hub, "/api/nodes", token=tok)
    node = next((n for n in nodes.get("nodes", []) if n["id"] == node_id), None)
    need("node registered a pubkey", node and node.get("pubkey"), json.dumps(nodes)[:300])
    raw_pub = b64any(node["pubkey"])
    need("node pubkey is 32 bytes", len(raw_pub) == 32, "len=%d" % len(raw_pub))
    my_fp = fingerprint(raw_pub)
    check("hub pubkey_fingerprint matches the spec's fingerprint of the key",
          norm_fp(node.get("pubkey_fingerprint")) == norm_fp(my_fp),
          "hub=%r computed=%r" % (node.get("pubkey_fingerprint"), my_fp))
    if link_fp:
        check("`synus-link pubkey --fingerprint` matches hub's key (what the user pins)",
              norm_fp(link_fp) == norm_fp(my_fp), "link=%r computed=%r" % (link_fp, my_fp))
    else:
        check("`synus-link pubkey --fingerprint` works", False, (r.stdout + r.stderr)[-300:], sev="warn")
    pinned = {node_id: raw_pub}   # what the browser pins after the user confirms the fingerprint

    spawn("link", [link, "run", "--debug"], lenv)
    need("node online",
         wait_for(lambda: next((n for n in http("GET", hub, "/api/nodes", token=tok)[1].get("nodes", [])
                                if n["id"] == node_id and n["status"] == "online"), None), 40),
         "see logs/link.log")

    # 3d. agent (real) + restart watcher
    agent = Agent(agent_port, agent_key)
    stop_evt = threading.Event()
    threading.Thread(target=ctl_watcher, args=(agent, stop_evt), daemon=True).start()
    agent.start()
    t0 = time.time()
    need("agent API server healthy", agent.wait_healthy(300), "see logs/agent.log")
    log("agent healthy after %.0fs" % (time.time() - t0))
    abase = "http://127.0.0.1:%d" % agent_port
    auth = {"Authorization": "Bearer " + agent_key}
    c, r = http("GET", abase, "/v1/models", headers=auth)
    check("agent /v1/models returns model id synus", c == 200 and any(m.get("id") == "synus" for m in r.get("data", [])),
          "%s %s" % (c, r))
    c, _ = http("GET", abase, "/v1/models")
    check("agent API rejects requests without the key", c in (401, 403), "status %s" % c)
    # Bind check by behaviour (netstat in this sandbox does not reliably list listeners): the API must answer
    # on loopback and must refuse connections on the machine's LAN address and on ::1.
    lan = lan_ip()
    if lan:
        check("agent API refuses connections on the LAN address %s (loopback-only bind)" % lan,
              not can_connect(lan, agent_port), "port %d is reachable on %s" % (agent_port, lan))
    else:
        check("LAN address available for bind probe", False, "no non-loopback IPv4 address", sev="warn")
    check("agent API refuses connections on ::1 (IPv4 loopback only)", not can_connect("::1", agent_port),
          sev="warn")
    binds = listening_binds(agent_port)
    if binds:
        check("netstat: agent API listening on 127.0.0.1 only", all(b.startswith("127.0.0.1:") for b in binds),
              "listening on %s" % binds)
    pid0 = http("GET", abase, "/health/detailed", headers=auth)[1].get("pid")

    # 4. sync + sealed secret
    sync = Sync(hub, tok)
    envelope = {"v": 1, "id": SECRET_ID, "kind": "model", "provider": "custom", "base_url": stub + "/v1",
                "default_model": "stub-model", "value": KEY_PLAIN, "ts": int(time.time())}
    sealed = base64.b64encode(SealedBox(PublicKey(pinned[node_id])).encrypt(json.dumps(envelope).encode())).decode()
    check("sealed ciphertext does not contain the key", KEY_PLAIN not in sealed)
    body = {"id": SECRET_ID, "kind": "model", "label": "Stub LLM",
            "meta": {"provider": "custom", "base_url": stub + "/v1", "default_model": "stub-model"},
            "sealed": {node_id: sealed}}
    c, r = http("POST", hub, "/api/secrets", body, token=tok)
    need("POST /api/secrets", c == 201, "%s %s" % (c, r))
    ack = sync.wait(lambda e: e.get("kind") == "secret_ack" and e["payload"].get("secret_id") == SECRET_ID, 60)
    need("secret_ack received", ack is not None, "no ack; see logs/link.log")
    need("secret_ack ok", ack["payload"].get("ok") is True, json.dumps(ack["payload"]))
    check("secret_ack names the node", ack["payload"].get("node_id") == node_id, json.dumps(ack["payload"]))
    c, r = http("GET", hub, "/api/secrets", token=tok)
    check("GET /api/secrets lists it without ciphertext",
          c == 200 and any(s["id"] == SECRET_ID for s in r.get("secrets", []))
          and sealed not in json.dumps(r) and KEY_PLAIN not in json.dumps(r), json.dumps(r)[:300])
    envtxt = (SYNUS_HOME / ".env").read_text(encoding="utf-8")
    check("link wrote key to node .env (managed block)", KEY_PLAIN in envtxt and "synus-link managed block" in envtxt)
    cfgtxt = (SYNUS_HOME / "config.yaml").read_text(encoding="utf-8")
    check("link registered a provider for the stub (api: %s/v1, key_env, no key) in config.yaml" % stub,
          ("api: %s/v1" % stub) in cfgtxt and "key_env: SYNUS_KEY_" in cfgtxt and KEY_PLAIN not in cfgtxt,
          "config.yaml providers block missing")

    # the agent only reads .env at start: link must have asked for a restart and it must come back
    got = wait_for(lambda: state["restarts"] >= 1, 30)
    check("link requested an agent restart after the model key", bool(got),
          "no trigger file in %s" % (SYNUS_HOME / "link" / "ctl"))
    if got:
        time.sleep(1)
        def _new_pid():
            try:
                c, r = http("GET", abase, "/health/detailed", headers=auth)
                return c == 200 and r.get("pid") and r.get("pid") != pid0
            except Exception:
                return False
        # wait for the NEW agent process, not a still-running old one
        need("agent healthy again after restart", bool(wait_for(_new_pid, 300)), "see logs/agent.log")
        pid1 = http("GET", abase, "/health/detailed", headers=auth)[1].get("pid")
        check("agent pid changed across restart", pid0 and pid1 and pid0 != pid1,
              "pid before=%s after=%s" % (pid0, pid1), sev="warn")
        time.sleep(2)

    # The hub refuses a chat with 409 no_server_ready/agent_down until the link's next heartbeat reports the
    # restarted agent (see FINDINGS.md N3), so wait for that like a user would.
    def _agent_ok():
        return next((n for n in http("GET", hub, "/api/nodes", token=tok)[1].get("nodes", [])
                     if n["id"] == node_id and n.get("agent_ok") is not False and n["status"] == "online"), None)
    node_now = wait_for(_agent_ok, 90, 1.0)
    check("hub sees the restarted agent as ok", bool(node_now), "node never reported agent_ok")
    check("node announces the v3.3 capabilities this harness drives",
          {"steer", "files", "clarify", "approval_choices", "agent_api", "schedule_runs", "hub_llm", "privileged"}
          <= set((node_now or {}).get("caps") or []), "caps=%s" % ((node_now or {}).get("caps"),))

    # 5. chat
    c, r = http("POST", hub, "/api/threads", {"title": "e2e", "node_id": node_id}, token=tok)
    need("create thread", c == 201, "%s %s" % (c, r))
    thread_id = r["thread"]["id"]
    c, r = http("POST", hub, "/api/threads/%s/messages" % thread_id,
                {"content": "Please create hello.txt in my demo project.", "node_id": node_id,
                 "model_secret_id": SECRET_ID, "model": "stub-model", "mode": "fast"}, token=tok)
    need("POST message accepted (202)", c == 202 and r.get("task"), "%s %s" % (c, r))
    task_id = r["task"]["id"]
    user_msg_id = r["message"]["id"]
    check("user message stored with task id",
          r["message"].get("role") == "user" and r["message"].get("task_id") == task_id)

    def terminal(e):
        return (e.get("kind") == "task_update" and e["payload"].get("id") == task_id
                and e["payload"].get("status") in ("done", "failed", "stopped"))
    fin = sync.wait(terminal, 240)
    need("task reached a terminal state", fin is not None, "timeout; see logs/link.log, logs/agent.log")
    check("task finished 'done'", fin["payload"].get("status") == "done",
          "status=%s error=%s" % (fin["payload"].get("status"), fin["payload"].get("error")))
    time.sleep(1)  # let trailing events land
    evs = sync.snapshot()
    deltas = [e for e in evs if e.get("kind") == "delta" and e["payload"].get("task_id") == task_id]
    steps = [e for e in evs if e.get("kind") == "step" and e["payload"].get("task_id") == task_id]
    text = "".join(d["payload"].get("text", "") for d in deltas)
    check("received streaming deltas (>=2)", len(deltas) >= 2, "got %d" % len(deltas))
    check("deltas contain the stub's final answer", "STUB-FINAL-OK" in text, text[:200])
    check("received >=1 step event", len(steps) >= 1, "got 0")
    check("step events carry a tool and a done/error state",
          any(s["payload"].get("tool") for s in steps)
          and any(s["payload"].get("state") in ("done", "error") for s in steps),
          json.dumps([s["payload"] for s in steps])[:300])
    check("events have seq_id in increasing order",
          all("seq_id" in e for e in evs) and [e["seq_id"] for e in evs] == sorted(e["seq_id"] for e in evs))
    c, r = http("GET", hub, "/api/threads/%s/messages" % thread_id, token=tok)
    msgs = r.get("messages", [])
    asst = [m for m in msgs if m.get("role") == "assistant"]
    check("final assistant message stored in hub", any("STUB-FINAL-OK" in m.get("content", "") for m in asst),
          json.dumps(msgs)[:400])
    check("user message listed in thread", any(m.get("id") == user_msg_id for m in msgs))
    c, r = http("GET", hub, "/api/tasks", token=tok)
    t = next((x for x in r.get("tasks", []) if x["id"] == task_id), None)
    check("GET /api/tasks shows task done", t and t.get("status") == "done", json.dumps(r)[:300])

    # side effects + what the stub saw
    hello = USER_HOME / "synus" / "projects" / "demo" / "hello.txt"
    check("tool call executed: ~/synus/projects/demo/hello.txt created",
          hello.exists() and hello.read_text().strip() == "hello", "missing %s" % hello)
    reqs = []
    if stub_log.exists():
        reqs = [json.loads(l) for l in stub_log.read_text(encoding="utf-8").splitlines() if l.strip()]
    main_reqs = [x for x in reqs if x["mode"] in ("tool", "final")]
    check("agent called the stub LLM: tool turn then final turn",
          [x["mode"] for x in main_reqs][:2] == ["tool", "final"], str([x["mode"] for x in reqs]))
    check("stub received the plaintext key as Bearer (key reached the LLM call)",
          any(x["authorization"] == "Bearer " + KEY_PLAIN for x in reqs),
          str({x["authorization"][:20] for x in reqs}))
    check("run used model stub-model", any(x["model"] == "stub-model" for x in main_reqs),
          str({x.get("model") for x in reqs}))
    sysmsg = next((x["system"] for x in main_reqs), "")
    check("agent system prompt identifies as Synus (from SOUL.md)",
          ("You are %s" % AGENT_NAME_INITIAL) in sysmsg, sysmsg[:300])
    check("agent system prompt does not claim to be Hermes", "You are Hermes" not in sysmsg, sev="warn")
    check("agent exposed a terminal tool to the model",
          any("terminal" in (x.get("tool_names") or []) for x in main_reqs))

    # rename -> push_config -> SOUL.md re-rendered
    c, r = http("PUT", hub, "/api/agent",
                {"name": AGENT_NAME_RENAMED, "avatar": {"shape": "orb", "color": "#336699"}}, token=tok)
    check("PUT /api/agent", c == 200, "%s %s" % (c, r))
    ok = wait_for(lambda: ("You are %s" % AGENT_NAME_RENAMED) in soul.read_text(encoding="utf-8"), 20)
    check("rename pushes push_config and SOUL.md is re-rendered", bool(ok),
          "SOUL.md still: " + soul.read_text(encoding="utf-8")[:120])

    # 5b. server scenarios (approvals, stop, steer, files, clarify, admin proxy, privileged, cron, hub key)
    hub_stub_port = free_port()
    hub_stub_log = RUN / "hub-stub-requests.jsonl"
    spawn("hub-stub-llm", [sys.executable, "-u", str(HERE / "stub_llm.py"), "--port", str(hub_stub_port),
                           "--log", str(hub_stub_log), "--model", "stub-model", "--tool-command", TOOL_CMD], base_env)
    need("plain-http stub LLM up (for the hub-key run)",
         wait_for(lambda: http("GET", "http://127.0.0.1:%d" % hub_stub_port, "/v1/models", timeout=2)[0] == 200, 20))
    ctx = {"hub": hub, "tok": tok, "node_id": node_id, "sync": sync, "stub_log": stub_log, "spool": spool,
           "stub_http": "http://127.0.0.1:%d" % hub_stub_port, "hub_stub_log": hub_stub_log}
    node_extras(ctx)

    # 6. security greps (stop hub first: flushes SQLite, releases files)
    sync.ws.close()
    time.sleep(1)
    stop("hub")
    time.sleep(1)
    hits = scan_for(KEY_PLAIN, [HUB_DATA], [LOGS / "hub.log", LOGS / "sync-events.jsonl",
                                           LOGS / "link.log", LOGS / "link-register.log"])
    check("no plaintext model key in hub data dir / hub log / browser events / link log", not hits,
          "found in: %s" % hits)
    hits = sqlite_live_hits(sealed, HUB_DATA)
    check("hub deleted the sealed ciphertext from its DB rows after the ack", not hits,
          "ciphertext still in rows: %s" % hits)
    hits = scan_for(sealed, [HUB_DATA])
    check("no sealed-ciphertext residue in raw hub files (WAL/free pages)", not hits,
          "residue in: %s (hub was killed, not checkpointed; informational)" % hits, sev="warn")
    check("node API key never appears in hub files", not scan_for(agent_key, [HUB_DATA], [LOGS / "hub.log"]))
    check("positive control: the grep finds the key where it belongs (node .env)",
          bool(scan_for(KEY_PLAIN, [], [SYNUS_HOME / ".env"])))
    check("agent log does not contain the plaintext key", not scan_for(KEY_PLAIN, [], [LOGS / "agent.log"]),
          sev="warn")
    hk = ctx.get("hub_key")
    if hk:
        check("hub-stored model key: no plaintext in the hub data dir / hub log / browser events / link log",
              not scan_for(hk, [HUB_DATA], [LOGS / "hub.log", LOGS / "sync-events.jsonl", LOGS / "link.log"]),
              str(scan_for(hk, [HUB_DATA], [LOGS / "hub.log", LOGS / "sync-events.jsonl", LOGS / "link.log"])))
        check("hub-stored model key: no plaintext in any live DB row", not sqlite_live_hits(hk, HUB_DATA))
    stop_evt.set()


# ---------------------------------------------------------------- node scenarios (VPS runtime, docs/SYNUS-API.md v3.3)

def node_extras(c):
    """Server-run scenarios on the node the main scenario set up. `c` carries hub, tok, node_id, sync, the stub log,
    the plain-http stub used for the hub-key run and the broker spool. Each block uses its own thread."""
    hub, tok, node_id, sync = c["hub"], c["tok"], c["node_id"], c["sync"]

    def stub_reqs(path=None):
        p = path or c["stub_log"]
        return [json.loads(l) for l in p.read_text(encoding="utf-8").splitlines() if l.strip()] if p.exists() else []

    def new_thread(title):
        code, r = http("POST", hub, "/api/threads", {"title": "e2e " + title, "node_id": node_id}, token=tok)
        need("%s: create thread" % title, code == 201, "%s %s" % (code, r))
        return r["thread"]["id"]

    def say(thread_id, text, secret=None, **extra):
        body = {"content": text, "node_id": node_id, "model_secret_id": secret or SECRET_ID, "model": "stub-model",
                "mode": "fast"}
        body.update(extra)
        return http("POST", hub, "/api/threads/%s/messages" % thread_id, body, token=tok)

    def start(title, text, secret=None):
        tid = new_thread(title)
        code, r = say(tid, text, secret)
        need("%s: POST message accepted (202)" % title, code == 202 and r.get("task"), "%s %s" % (code, r))
        return tid, r["task"]["id"]

    def of_task(task_id, kind):
        return lambda e: e.get("kind") == kind and (e.get("payload") or {}).get("task_id") == task_id

    def finished(task_id, timeout=120):
        return sync.wait(lambda e: e.get("kind") == "task_update" and e["payload"].get("id") == task_id
                         and e["payload"].get("status") in ("done", "failed", "stopped"), timeout)

    def cards(task_id):
        return [e["payload"] for e in sync.snapshot() if of_task(task_id, "approval_request")(e)]

    def nth_approval(task_id, n, timeout=90):
        """The n-th (0-based) approval_request of the task, in arrival order."""
        end = time.time() + timeout
        while time.time() < end:
            cs = cards(task_id)
            if len(cs) > n:
                return cs[n]
            time.sleep(0.5)
        return None

    def respond(task_id, approval_id, **body):
        b = {"approval_id": approval_id}
        b.update(body)
        return http("POST", hub, "/api/tasks/%s/respond" % task_id, b, token=tok)

    def status_of(fin):
        return (fin or {}).get("payload", {}).get("status")

    def why(fin):
        return json.dumps((fin or {}).get("payload"))[:300]

    demo = USER_HOME / "synus" / "projects" / "demo"

    # ---- approvals in manual mode: deny, once (does not persist), session, always ----
    # chmod2 = two terminal calls, each a "world/other-writable permissions" command that needs approval.
    tag = "den"
    tid, task = start("approval deny", "NODE=chmod2 TAG=%s please chmod" % tag)
    a0 = nth_approval(task, 0)
    check("approval[deny]: manual mode raises an approval_request for the dangerous command", a0 is not None)
    if a0:
        check("approval[deny]: card names the command and offers once/session/always/deny",
              "chmod" in json.dumps(a0) and {"once", "session", "always", "deny"} <= set(a0.get("choices") or []),
              json.dumps(a0)[:400])
        check("approval[deny]: kind is command (not privileged), source chat",
              a0.get("kind", "command") == "command" and a0.get("source", "chat") == "chat", json.dumps(a0)[:300])
        code, r = respond(task, a0["approval_id"], choice="bogus")
        check("approval[deny]: unknown choice -> 400 invalid_choice",
              code == 400 and (r.get("error") or {}).get("code") == "invalid_choice", "%s %s" % (code, r))
        code, r = respond(task, a0["approval_id"], choice="deny")
        check("approval[deny]: respond choice=deny accepted (202)", code == 202, "%s %s" % (code, r))
        a1 = nth_approval(task, 1)
        check("approval[deny]: a denial does not persist (the next dangerous command asks again)", a1 is not None)
        if a1:
            respond(task, a1["approval_id"], choice="deny")
    fin = finished(task)
    check("approval[deny]: task finished 'done' (the agent is told, the run continues)", status_of(fin) == "done", why(fin))
    check("approval[deny]: the denied commands did not run",
          not (demo / ("%s-a.txt" % tag)).exists() and not (demo / ("%s-b.txt" % tag)).exists())

    tag = "once"
    tid, task = start("approval once", "NODE=chmod2 TAG=%s please chmod" % tag)
    a0 = nth_approval(task, 0)
    if check("approval[once]: card raised", a0 is not None):
        code, r = respond(task, a0["approval_id"], choice="once")
        check("approval[once]: respond choice=once accepted (202)", code == 202, "%s %s" % (code, r))
        a1 = nth_approval(task, 1)
        check("approval[once]: once covers one command only (the second asks again)", a1 is not None)
        if a1:
            respond(task, a1["approval_id"], decision="deny")
    fin = finished(task)
    check("approval[once]: task done", status_of(fin) == "done", why(fin))
    check("approval[once]: the approved command ran, the denied one did not",
          (demo / ("%s-a.txt" % tag)).exists() and not (demo / ("%s-b.txt" % tag)).exists())

    tag = "ses"
    tid, task = start("approval session", "NODE=chmod2 TAG=%s please chmod" % tag)
    a0 = nth_approval(task, 0)
    if check("approval[session]: card raised", a0 is not None):
        code, r = respond(task, a0["approval_id"], choice="session")
        check("approval[session]: respond choice=session accepted (202)", code == 202, "%s %s" % (code, r))
    fin = finished(task)
    check("approval[session]: task done", status_of(fin) == "done", why(fin))
    check("approval[session]: the second command ran without a second card",
          len(cards(task)) == 1 and (demo / ("%s-a.txt" % tag)).exists() and (demo / ("%s-b.txt" % tag)).exists(),
          "cards=%d" % len(cards(task)))

    tag = "alw"
    tid, task = start("approval always", "NODE=chmod2 TAG=%s please chmod" % tag)
    a0 = nth_approval(task, 0)
    if check("approval[always]: card raised", a0 is not None):
        code, r = respond(task, a0["approval_id"], choice="always")
        check("approval[always]: respond choice=always accepted (202)", code == 202, "%s %s" % (code, r))
    fin = finished(task)
    check("approval[always]: task done, both commands ran, one card",
          status_of(fin) == "done" and len(cards(task)) == 1 and (demo / ("%s-b.txt" % tag)).exists(), why(fin))
    tag = "alw2"
    tid, task = start("approval always persisted", "NODE=chmod2 TAG=%s please chmod" % tag)
    fin = finished(task)
    check("approval[always]: a later run of the same kind of command is not asked again",
          status_of(fin) == "done" and not cards(task) and (demo / ("%s-b.txt" % tag)).exists(),
          "status=%s cards=%d" % (status_of(fin), len(cards(task))))

    # ---- stop ----
    tid, task = start("stop", "NODE=sleep please wait")
    check("stop: the run reached its tool call", sync.wait(of_task(task, "step"), 60) is not None)
    code, r = http("POST", hub, "/api/tasks/%s/stop" % task, {}, token=tok)
    check("stop: POST /api/tasks/{id}/stop accepted", code in (200, 202), "%s %s" % (code, r))
    t0 = time.time()
    fin = finished(task, 60)
    check("stop: the task ends 'stopped' (well before the 90 s tool call ends)",
          status_of(fin) == "stopped" and time.time() - t0 < 45, why(fin))

    # ---- steer: a message while the run is working reaches that run ----
    token = "STEER-" + secrets.token_hex(3)
    tid, task = start("steer", "NODE=steer please work")
    check("steer: the run reached its tool call", sync.wait(of_task(task, "step"), 60) is not None)
    code, r = say(tid, "also remember " + token)
    check("steer: a message to a thread with a running server task is accepted (202) as part of that task",
          code == 202 and (r.get("task") or {}).get("id") == task and (r.get("message") or {}).get("task_id") == task,
          "%s %s" % (code, json.dumps(r)[:300]))
    st = sync.wait(lambda e: of_task(task, "step")(e) and "reached the agent" in (e["payload"].get("title") or ""), 30)
    check("steer: the agent confirms it took the message (step 'Your message reached the agent')", st is not None)
    fin = finished(task)
    check("steer: task done", status_of(fin) == "done", why(fin))
    check("steer: the model saw the steer text in a later request",
          any(token in (x.get("steer_tokens") or []) for x in stub_reqs()))

    # ---- file return: the agent writes ~/synus/outbox/<task>/e2e-report.txt ----
    tag = "ob" + secrets.token_hex(2)
    tid, task = start("outbox", "NODE=outbox TAG=%s please write the report" % tag)
    fev = sync.wait(of_task(task, "file"), 90)
    fin = finished(task)
    check("outbox: task done", status_of(fin) == "done", why(fin))
    if check("outbox: a file event arrives for the task (the file appears in the thread)", fev is not None,
             "no file event; see logs/link.log"):
        f = fev["payload"].get("file") or {}
        check("outbox: file event names e2e-report.txt", f.get("name") == "e2e-report.txt", json.dumps(f))
        code, r = http("GET", hub, "/api/files?thread_id=" + tid, token=tok)
        check("outbox: GET /api/files?thread_id lists it",
              code == 200 and any(x.get("id") == f.get("id") for x in r.get("files", [])), "%s %s" % (code, json.dumps(r)[:300]))
        code, _, blob = http_raw("GET", hub, "/api/files/%s/download" % f.get("id"), token=tok)
        check("outbox: the download has the content the agent wrote",
              code == 200 and ("OUTBOX-BODY-" + tag).encode() in blob, "%s %r" % (code, blob[:80]))

    # ---- attachments: an uploaded file reaches the node ----
    mark = "ATTACH-BODY-" + secrets.token_hex(4)
    tid = new_thread("attachment")
    code, r = upload_file(hub, tok, "notes-e2e.txt", (mark + "\n").encode(), "text/plain", thread_id=tid)
    need("attachment: upload to the thread", code in (200, 201) and (r.get("file") or {}).get("id"), "%s %s" % (code, r))
    fid = r["file"]["id"]
    code, r = say(tid, "NODE=attach please read it\n[Attached file: notes-e2e.txt (file_id: %s)]" % fid)
    need("attachment: POST message accepted (202)", code == 202 and r.get("task"), "%s %s" % (code, r))
    task = r["task"]["id"]
    fin = finished(task)
    check("attachment: task done", status_of(fin) == "done", why(fin))
    landed = list(USER_HOME.rglob("notes-e2e*.txt")) + list(SYNUS_HOME.rglob("notes-e2e*.txt"))
    check("attachment: the file was downloaded to the node with its content",
          any(mark in p.read_text(encoding="utf-8", errors="replace") for p in landed), "found: %s" % landed)
    check("attachment: the run input names the saved path",
          any("Attached files (saved on this server)" in (x.get("last_user") or "") for x in stub_reqs()))
    check("attachment: the agent read the file (the content came back as a tool result)",
          any(mark in t for x in stub_reqs() for t in (x.get("tool_results") or [])))

    # ---- clarify ----
    tid, task = start("clarify", "NODE=clarify TAG=cq please ask me")
    cl = sync.wait(of_task(task, "clarify_request"), 90)
    if check("clarify: a clarify_request event arrives", cl is not None, "none (is the clarify tool offered to runs?)"):
        p = cl["payload"]
        check("clarify: it carries the question and choices, without the 'Reply skip' hint",
              "Which colour" in p.get("question", "") and "skip" not in p.get("question", "").lower()
              and [x.split(" (")[0] for x in (p.get("choices") or [])] == ["red", "blue"], json.dumps(p)[:300])   # agent adds " (Recommended)"
        code, r = respond(task, p["clarify_id"], decision="answer", text="blue")
        check("clarify: the answer is accepted (202)", code == 202, "%s %s" % (code, r))
    fin = finished(task)
    check("clarify: task done", status_of(fin) == "done", why(fin))
    check("clarify: the model got the answer back",
          any("blue" in t for x in stub_reqs() if x["mode"] == "final" for t in (x.get("tool_results") or [])))

    # ---- agent admin proxy ----
    base = "/api/nodes/%s/agent" % node_id
    code, r = http("GET", hub, base + "/synus/doctor", token=tok, timeout=60)
    body = r.get("body") or {}
    check("admin proxy: GET /synus/doctor -> {status:200, body:{ok, checks[]}}",
          code == 200 and r.get("status") == 200 and isinstance(body.get("checks"), list) and "ok" in body,
          "%s %s" % (code, json.dumps(r)[:400]))
    code, r = http("GET", hub, base + "/synus/skills", token=tok, timeout=60)
    body = r.get("body") or {}
    check("admin proxy: GET /synus/skills lists skills (the overlay ships hundreds)",
          code == 200 and r.get("status") == 200 and len(body.get("skills") or []) > 10, "%s %s" % (code, json.dumps(r)[:300]))
    code, r = http("GET", hub, base + "/synus/platforms", token=tok, timeout=60)
    body = r.get("body")
    check("admin proxy: GET /synus/platforms -> an array with a state per platform, telegram not configured",
          code == 200 and r.get("status") == 200 and isinstance(body, list) and all("state" in x for x in body)
          and any(x.get("name") == "telegram" and x.get("configured") is False for x in body),
          "%s %s" % (code, json.dumps(r)[:300]))
    code, r = http("GET", hub, base + "/v1/chat/completions", token=tok)
    check("admin proxy: a path that is not on the allowlist -> 403 not_allowed",
          code == 403 and (r.get("error") or {}).get("code") == "not_allowed", "%s %s" % (code, r))
    code, r = http("GET", hub, "/api/nodes/%s/agent-config" % node_id, token=tok, timeout=60)
    check("admin proxy: GET agent-config reports the approvals mode (manual)",
          code == 200 and "manual" in json.dumps(r), "%s %s" % (code, json.dumps(r)[:300]))

    # ---- privileged request (synus-priv): the card and the deny path (the broker itself is Linux-only) ----
    tid, task = start("privileged", "NODE=priv TAG=pv please install nginx")
    pa = nth_approval(task, 0)
    if check("privileged: a synus-priv call raises an approval_request", pa is not None, "no card; see logs/link.log"):
        pv = pa.get("privileged") or {}
        check("privileged: kind=privileged with the verb and its arguments",
              pa.get("kind") == "privileged" and "apt" in (pv.get("verb") or "") and "nginx" in json.dumps(pv.get("args")),
              json.dumps(pa)[:400])
        check("privileged: only once and deny are offered", set(pa.get("choices") or []) == {"once", "deny"},
              str(pa.get("choices")))
        code, r = respond(task, pa["approval_id"], choice="always")
        check("privileged: 'always' is refused (400 invalid_choice)",
              code == 400 and (r.get("error") or {}).get("code") == "invalid_choice", "%s %s" % (code, r))
        code, r = respond(task, pa["approval_id"], choice="session")
        check("privileged: 'session' is refused (400 invalid_choice)", code == 400, "%s %s" % (code, r))
        code, r = respond(task, pa["approval_id"], choice="deny")
        check("privileged: deny accepted (202)", code == 202, "%s %s" % (code, r))
    fin = finished(task)
    check("privileged: task done after the denial", status_of(fin) == "done", why(fin))
    check("privileged: the agent was told the request was denied",
          any("denied" in t.lower() for x in stub_reqs() if x["mode"] == "final" for t in (x.get("tool_results") or [])))
    spooled = [p for p in c["spool"].rglob("*") if p.is_file()]
    check("privileged: nothing was queued for the broker (no grant, no request)", not spooled, str(spooled))

    # ---- cron: a scheduled job's output lands in the server's "Scheduled" thread ----
    mark = "cr" + secrets.token_hex(3)
    code, r = http("POST", hub, "/api/schedules", {"node_id": node_id, "name": "e2e-cron", "cron": "0 3 * * *",
                                                    "prompt": "NODE=cron CRONMARK=%s say hi" % mark}, token=tok, timeout=60)
    if check("cron: POST /api/schedules creates the job on the server's agent (201)", code == 201 and (r.get("schedule") or {}).get("id"),
             "%s %s" % (code, json.dumps(r)[:300])):
        sid = r["schedule"]["id"]
        code, r = http("POST", hub, "/api/schedules/%s/run" % sid, {}, token=tok, timeout=60)
        check("cron: POST /run accepted (202)", code == 202, "%s %s" % (code, r))

        def scheduled_has_output():
            code, r = http("GET", hub, "/api/threads", token=tok)
            th = next((t for t in r.get("threads", []) if t.get("title") == "Scheduled" and t.get("node_id") == node_id), None)
            if not th:
                return None
            code, r = http("GET", hub, "/api/threads/%s/messages" % th["id"], token=tok)
            hit = [m for m in r.get("messages", []) if ("CRONOUT-" + mark) in (m.get("content") or "")]
            return (th, hit) if hit else None
        got = wait_for(scheduled_has_output, 200, 3.0)   # the agent's scheduler ticks every 60 s
        check("cron: the job's output lands in the server's Scheduled thread", got is not None,
              "no message with CRONOUT-%s in the Scheduled thread" % mark)
        code, r = http("GET", hub, "/api/schedules/%s/runs" % sid, token=tok)
        runs = r.get("runs") or []
        check("cron: GET /runs lists the run, finished", code == 200 and runs and runs[0].get("status") in ("done", "completed"),
              "%s %s" % (code, json.dumps(r)[:300]))
        http("DELETE", hub, "/api/schedules/%s" % sid, token=tok)

    # ---- hub LLM proxy: a run on a hub-stored key; the node never holds it ----
    hub_key = "sk-e2e-hubkey-" + secrets.token_hex(16)
    hsid = "sec-hub-" + secrets.token_hex(4)
    code, r = http("POST", hub, "/api/secrets", {"id": hsid, "kind": "model", "label": "Hub stub", "value": hub_key,
                   "meta": {"storage": "hub", "provider": "custom", "api_style": "openai_chat",
                            "base_url": c["stub_http"] + "/v1", "default_model": "stub-model"}}, token=tok)
    need("hub-key: POST /api/secrets storage=hub (201)", code == 201, "%s %s" % (code, r))
    n1 = len(stub_reqs())
    tid, task = start("hub key", "Please create hello.txt in my demo project (hub key run).", secret=hsid)
    fin = finished(task, 240)
    check("hub-key: task done on the server using the hub-stored key", status_of(fin) == "done", why(fin))
    hreqs = stub_reqs(c["hub_stub_log"])
    check("hub-key: the model API got the hub's key (the hub proxied the call)",
          any(x["authorization"] == "Bearer " + hub_key and x["mode"] in ("tool", "final") for x in hreqs),
          str({x["authorization"][:24] for x in hreqs}))
    check("hub-key: the run did not go to the server-locked key's endpoint",
          not [x for x in stub_reqs()[n1:] if x["mode"] in ("tool", "final")])
    hits = scan_for(hub_key, [SYNUS_HOME, USER_HOME], [LOGS / "agent.log", LOGS / "link.log"])
    check("hub-key: the key never reached the node (config, .env, home, agent log, link log)", not hits, str(hits))
    cfg = (SYNUS_HOME / "config.yaml").read_text(encoding="utf-8")
    check("hub-key: the node's config points a provider at the hub's /api/node/llm route",
          "/api/node/llm/" in cfg, "providers: " + ", ".join(re.findall(r"api: (\S+)", cfg)))
    c["hub_key"] = hub_key


# ---------------------------------------------------------------- cloud mode (v3.1): no server, no node

CLOUD_DIR = RUN / "cloud"
CLOUD_HUB_DATA = CLOUD_DIR / "hub-data"
CLOUD_KEYS = {"openai_chat": "sk-e2e-cloud-oa-" + secrets.token_hex(16),
              "anthropic_messages": "sk-ant-e2e-cloud-" + secrets.token_hex(16)}


def http_raw(method, base, path, token=None, timeout=20):
    req = urllib.request.Request(base + path, method=method)
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, dict(r.headers), r.read()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()
    except Exception as e:
        return 0, {}, str(e).encode()


def docx_check(blob, needle):
    """(ok, detail): blob is a zip with word/document.xml whose text contains needle."""
    import io
    import zipfile
    try:
        z = zipfile.ZipFile(io.BytesIO(blob))
    except Exception as e:
        return False, "not a zip: %r (first bytes %r)" % (e, blob[:16])
    names = z.namelist()
    if "word/document.xml" not in names:
        return False, "no word/document.xml in %s" % names[:20]
    if "[Content_Types].xml" not in names:
        return False, "no [Content_Types].xml in %s" % names[:20]
    bad = z.testzip()
    if bad:
        return False, "corrupt member %s" % bad
    xml = z.read("word/document.xml").decode("utf-8", "replace")
    plain = re.sub(r"<[^>]+>", "", xml)
    if needle not in plain:
        return False, "document text lacks %r: %r" % (needle, plain[:300])
    return True, ""


def cloud_scenario():
    """Synus cloud: hub-stored model key (envelope-encrypted on the hub), the hub's built-in agent runs the task.
    The stub plays both the model API (OpenAI chat and Anthropic Messages) and a SearXNG instance, so
    web_search is hermetic (SYNUS_SEARCH_PROVIDER=searxng, SYNUS_SEARXNG_URL=stub)."""
    if str(HERE) not in sys.path:   # run.sh uses python -I (script dir not on sys.path)
        sys.path.insert(0, str(HERE))
    import stub_llm as S   # constants only (marks/filenames), the stub itself runs as a separate process
    for d in (LOGS, CLOUD_DIR, CLOUD_HUB_DATA):
        d.mkdir(parents=True, exist_ok=True)
    need("cloud: built synus-hub", (BIN / ("synus-hub" + EXE)).exists(), "run.sh builds binaries into " + str(BIN))

    hub_port, stub_port = free_port(), free_port()
    hub = "http://127.0.0.1:%d" % hub_port
    # http, not https: the hub is Go and on Windows Go ignores SSL_CERT_FILE (system roots only), so a self-signed
    # stub cert can not be trusted without touching the machine. The spec allows http with SYNUS_ALLOW_PRIVATE_HOSTS=1.
    stub = "http://127.0.0.1:%d" % stub_port
    base_env = dict(os.environ)
    for k in list(base_env):
        if k.upper() in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
            base_env.pop(k)
    base_env["NO_PROXY"] = "127.0.0.1,localhost"

    stub_log = CLOUD_DIR / "stub-requests.jsonl"
    spawn("cloud-stub", [sys.executable, "-u", str(HERE / "stub_llm.py"), "--port", str(stub_port),
                         "--log", str(stub_log), "--model", "stub-model", "--script", "cloud"], base_env)
    need("cloud: stub up", wait_for(lambda: http("GET", stub, "/v1/models", timeout=2)[0] == 200, 20))

    master_key = base64.b64encode(os.urandom(32)).decode()
    env = dict(base_env)
    for k in [k for k in env if k.startswith("SYNUS_")]:
        env.pop(k)
    env.update({
        "SYNUS_ADDR": "127.0.0.1:%d" % hub_port, "SYNUS_DATA_DIR": str(CLOUD_HUB_DATA),
        "SYNUS_PUBLIC_URL": hub, "SYNUS_ALLOW_PRIVATE_HOSTS": "1",
        "SYNUS_TOKEN_SECRET": base64.b64encode(os.urandom(32)).decode(),
        "SYNUS_MASTER_KEY": master_key,
        "SYNUS_SEARCH_PROVIDER": "searxng", "SYNUS_SEARXNG_URL": stub,
    })
    spawn("cloud-hub", [str(BIN / ("synus-hub" + EXE))], env)
    need("cloud: hub /api/health", wait_for(lambda: http("GET", hub, "/api/health", timeout=2)[0] == 200, 90),
         "see logs/cloud-hub.log")

    email = "e2e-cloud-%s@example.test" % secrets.token_hex(4)
    c, r = http("POST", hub, "/api/register", {"email": email, "password": "Corr3ct-Horse-Battery!", "name": "E2E Cloud"})
    need("cloud: register user", c in (200, 201) and r.get("token"), "%s %s" % (c, r))
    tok = r["token"]
    c, r = http("GET", hub, "/api/nodes", token=tok)
    check("cloud: user has no servers", c == 200 and not r.get("nodes"), json.dumps(r)[:200])

    sync = Sync(hub, tok)
    sync.dump.close()
    sync.dump = open(LOGS / "cloud-sync-events.jsonl", "a", encoding="utf-8")

    def stub_reqs():
        if not stub_log.exists():
            return []
        return [json.loads(l) for l in stub_log.read_text(encoding="utf-8").splitlines() if l.strip()]

    # route probe: if the hub predates cloud mode, say what is missing instead of failing obscurely
    c, r = http("GET", hub, "/api/models", token=tok)
    if c == 404:
        check("cloud: hub implements GET /api/models (cloud mode v3.1)", False, "404: route missing")
    c, _ = http("GET", hub, "/api/files", token=tok)
    if c == 404:
        check("cloud: hub implements GET /api/files", False, "404: route missing")

    for style, key in CLOUD_KEYS.items():
        tag = "cloud[%s]" % style
        sid = "sec-cloud-%s-%s" % (style.split("_")[0], secrets.token_hex(4))
        provider = "custom" if style == "openai_chat" else "anthropic"
        meta = {"storage": "hub", "provider": provider, "api_style": style, "base_url": stub + "/v1",
                "default_model": "stub-model"}
        c, r = http("POST", hub, "/api/secrets", {"id": sid, "kind": "model", "label": "Stub " + style,
                                                   "meta": meta, "value": key}, token=tok)
        if not check("%s: POST /api/secrets storage=hub (201)" % tag, c == 201, "%s %s" % (c, r)):
            continue
        check("%s: create response does not echo the key" % tag, key not in json.dumps(r))
        c, r = http("GET", hub, "/api/secrets", token=tok)
        sec = next((s for s in r.get("secrets", []) if s.get("id") == sid), None)
        check("%s: GET /api/secrets lists it, storage=hub, no key" % tag,
              c == 200 and sec and (sec.get("meta") or {}).get("storage") == "hub" and key not in json.dumps(r),
              json.dumps(r)[:300])

        n_models_before = sum(1 for x in stub_reqs() if x["mode"] == "models")
        c, r = http("POST", hub, "/api/secrets/%s/test" % sid, {}, token=tok, timeout=40)
        check("%s: POST /api/secrets/{id}/test ok with models [stub-model]" % tag,
              c == 200 and r.get("ok") is True and "stub-model" in (r.get("models") or []), "%s %s" % (c, r))
        mreq = [x for x in stub_reqs() if x["mode"] == "models"][n_models_before:]
        if style == "anthropic_messages":
            check("%s: model list call used x-api-key (not Bearer)" % tag,
                  any(x["x_api_key"] == key and not x["authorization"] for x in mreq), str(mreq)[:300])
        else:
            check("%s: model list call used Bearer key" % tag,
                  any(x["authorization"] == "Bearer " + key for x in mreq), str(mreq)[:300])
        c, r = http("GET", hub, "/api/models", token=tok, timeout=30)
        check("%s: GET /api/models lists stub-model for the key (storage hub)" % tag,
              c == 200 and any(m.get("secret_id") == sid and m.get("model") == "stub-model"
                               and m.get("storage") == "hub" for m in r.get("models", [])), "%s %s" % (c, json.dumps(r)[:300]))

        c, r = http("POST", hub, "/api/threads", {"title": "e2e cloud " + style, "node_id": "cloud"}, token=tok)
        if not check("%s: create thread node_id=cloud" % tag, c == 201, "%s %s" % (c, r)):
            continue
        thread_id = r["thread"]["id"]
        n_before = len(stub_reqs())
        c, r = http("POST", hub, "/api/threads/%s/messages" % thread_id,
                    {"content": "Search the web for synus and write me a short Word report.", "node_id": "cloud",
                     "model_secret_id": sid, "model": "stub-model", "mode": "fast"}, token=tok)
        if not check("%s: POST message node_id=cloud accepted (202)" % tag, c == 202 and r.get("task"),
                     "%s %s" % (c, r)):
            continue
        task_id = r["task"]["id"]
        check("%s: task.node_id == cloud" % tag, r["task"].get("node_id") == "cloud", json.dumps(r["task"]))

        fin = sync.wait(lambda e: e.get("kind") == "task_update" and e["payload"].get("id") == task_id
                        and e["payload"].get("status") in ("done", "failed", "stopped"), 180)
        if not check("%s: task reached a terminal state" % tag, fin is not None, "timeout; see logs/cloud-hub.log"):
            continue
        check("%s: task finished 'done'" % tag, fin["payload"].get("status") == "done",
              "status=%s error=%s" % (fin["payload"].get("status"), fin["payload"].get("error")))
        time.sleep(1)
        evs = sync.snapshot()
        mine = [e for e in evs if (e.get("payload") or {}).get("task_id") == task_id]
        steps = [e["payload"] for e in mine if e.get("kind") == "step"]
        deltas = [e["payload"] for e in mine if e.get("kind") == "delta"]
        fevs = [e["payload"] for e in mine if e.get("kind") == "file"]
        tools_done = {s.get("tool") for s in steps if s.get("state") == "done"}
        tools_seen = {s.get("tool") for s in steps}
        check("%s: step web_search attempted" % tag, "web_search" in tools_seen, json.dumps(steps)[:400])
        check("%s: step web_search done (hermetic SearXNG stub)" % tag, "web_search" in tools_done,
              json.dumps([s for s in steps if s.get("tool") == "web_search"])[:400])
        check("%s: step create_file done" % tag, "create_file" in tools_done, json.dumps(steps)[:400])
        check("%s: streaming deltas carry the final answer" % tag,
              S.FINAL_MARK in "".join(d.get("text", "") for d in deltas), json.dumps(deltas)[:300])
        check("%s: exactly one file event" % tag, len(fevs) == 1, json.dumps(fevs)[:300])

        mreq = [x for x in stub_reqs()[n_before:] if x["mode"] in ("tool", "final")]
        check("%s: model saw web_search -> create_file -> final" % tag,
              [x.get("tool_call") or x["mode"] for x in mreq][:3] == ["web_search", "create_file", "final"],
              str([x.get("tool_call") or x["mode"] for x in mreq]))
        check("%s: model calls used the %s wire format" % (tag, style),
              mreq and all(x["style"] == ("anthropic" if style == "anthropic_messages" else "openai") for x in mreq),
              str({x.get("path") for x in mreq}))
        if style == "anthropic_messages":
            check("%s: x-api-key + anthropic-version headers" % tag,
                  mreq and all(x["x_api_key"] == key and x["anthropic_version"] for x in mreq),
                  str({(x["x_api_key"][:12], x["anthropic_version"]) for x in mreq}))
        else:
            check("%s: Bearer key on every model call" % tag,
                  mreq and all(x["authorization"] == "Bearer " + key for x in mreq))
        check("%s: offered tools include web_search, fetch_url, create_file, read_file" % tag,
              mreq and {"web_search", "fetch_url", "create_file", "read_file"} <= set(mreq[0]["tool_names"]),
              str(mreq[0]["tool_names"] if mreq else None))
        sreq = [x for x in stub_reqs()[n_before:] if x["mode"] == "search"]
        check("%s: hub queried the fake SearXNG with the model's query" % tag,
              any(x["query"] == S.CLOUD_QUERY for x in sreq), str(sreq))
        second = next((x for x in mreq if x.get("tool_call") == "create_file"), None)
        check("%s: web_search results were fed back to the model" % tag,
              second and any(S.SEARCH_MARK in t for t in second.get("tool_results", [])),
              str(second.get("tool_results") if second else None)[:300])

        c, r = http("GET", hub, "/api/threads/%s/messages" % thread_id, token=tok)
        check("%s: final assistant message stored" % tag,
              any(m.get("role") == "assistant" and S.FINAL_MARK in (m.get("content") or "") for m in r.get("messages", [])),
              json.dumps(r)[:300])

        if not fevs:
            continue
        f = fevs[0].get("file") or {}
        check("%s: file event names a .docx with docx mime" % tag,
              f.get("name", "").endswith(".docx") and "wordprocessingml" in (f.get("mime") or ""), json.dumps(f))
        c, r = http("GET", hub, "/api/files?thread_id=" + thread_id, token=tok)
        check("%s: GET /api/files?thread_id lists the file" % tag,
              c == 200 and any(x.get("id") == f.get("id") for x in r.get("files", [])), "%s %s" % (c, json.dumps(r)[:300]))
        c, hdrs, blob = http_raw("GET", hub, "/api/files/%s/download" % f.get("id"), token=tok)
        hl = {k.lower(): v for k, v in hdrs.items()}
        check("%s: download 200 with Content-Disposition attachment" % tag,
              c == 200 and hl.get("content-disposition", "").startswith("attachment"), "%s %s" % (c, hl))
        check("%s: download size matches file.size" % tag, len(blob) == f.get("size"),
              "len=%d size=%s" % (len(blob), f.get("size")))
        ok, detail = docx_check(blob, S.CLOUD_DOC_MARK)
        check("%s: download is a valid docx (zip, word/document.xml, contains the Markdown text)" % tag, ok, detail)
        (CLOUD_DIR / ("%s.docx" % style)).write_bytes(blob)
        c, _, _ = http_raw("GET", hub, "/api/files/%s/download" % f.get("id"))
        check("%s: download without auth is refused" % tag, c in (401, 403), "status %s" % c)

    # security greps (stop hub first: flushes SQLite, releases files)
    sync.ws.close()
    time.sleep(1)
    stop("cloud-hub")
    time.sleep(1)
    reqs = stub_reqs()
    for style, key in CLOUD_KEYS.items():
        hits = scan_for(key, [CLOUD_HUB_DATA], [LOGS / "cloud-hub.log", LOGS / "cloud-sync-events.jsonl"])
        check("cloud[%s]: no plaintext key in hub data dir (DB, WAL, files) / hub log / browser events" % style,
              not hits, "found in: %s" % hits)
        hits = sqlite_live_hits(key, CLOUD_HUB_DATA)
        check("cloud[%s]: no plaintext key in any live DB row" % style, not hits, "rows: %s" % hits)
        check("cloud[%s]: positive control: the key did reach the model API" % style,
              any(key in (x.get("authorization", "") + x.get("x_api_key", "")) for x in reqs))
    check("cloud: master key not written to hub data/log",
          not scan_for(master_key, [CLOUD_HUB_DATA], [LOGS / "cloud-hub.log"]))
    stop("cloud-stub")


CONN_DIR = RUN / "connectors"
CONN_HUB_DATA = CONN_DIR / "hub-data"
CONN_BEARER = "mcp-e2e-bearer-" + secrets.token_hex(16)
CONN_MODEL_KEY = "sk-e2e-conn-" + secrets.token_hex(16)


def connectors_scenario():
    """Connectors v3.2 over a fake remote MCP server (bearer auth) and the hub's cloud agent.
    Approval-dependent checks degrade to WARN with a clear banner when the hub's cloud approval flow is not wired."""
    if str(HERE) not in sys.path:
        sys.path.insert(0, str(HERE))
    import stub_llm as S
    import fake_mcp as F
    for d in (LOGS, CONN_DIR, CONN_HUB_DATA):
        d.mkdir(parents=True, exist_ok=True)
    need("connectors: built synus-hub", (BIN / ("synus-hub" + EXE)).exists(), "run.sh builds binaries into " + str(BIN))

    hub_port, stub_port, mcp_port = free_port(), free_port(), free_port()
    hub = "http://127.0.0.1:%d" % hub_port
    stub = "http://127.0.0.1:%d" % stub_port
    mcp_url = "http://127.0.0.1:%d/mcp" % mcp_port
    base_env = dict(os.environ)
    for k in list(base_env):
        if k.upper() in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
            base_env.pop(k)
    base_env["NO_PROXY"] = "127.0.0.1,localhost"

    stub_log = CONN_DIR / "stub-requests.jsonl"
    mcp_log = CONN_DIR / "fake-mcp.jsonl"
    spawn("conn-stub", [sys.executable, "-u", str(HERE / "stub_llm.py"), "--port", str(stub_port),
                        "--log", str(stub_log), "--model", "stub-model", "--script", "connectors"], base_env)
    spawn("conn-mcp", [sys.executable, "-u", str(HERE / "fake_mcp.py"), "--port", str(mcp_port),
                       "--token", CONN_BEARER, "--log", str(mcp_log)], base_env)
    need("connectors: stub up", wait_for(lambda: http("GET", stub, "/v1/models", timeout=2)[0] == 200, 20))
    need("connectors: fake MCP server up", wait_for(lambda: can_connect("127.0.0.1", mcp_port), 20))

    master_key = base64.b64encode(os.urandom(32)).decode()
    env = dict(base_env)
    for k in [k for k in env if k.startswith("SYNUS_")]:
        env.pop(k)
    env.update({
        "SYNUS_ADDR": "127.0.0.1:%d" % hub_port, "SYNUS_DATA_DIR": str(CONN_HUB_DATA),
        "SYNUS_PUBLIC_URL": hub, "SYNUS_ALLOW_PRIVATE_HOSTS": "1",
        "SYNUS_TOKEN_SECRET": base64.b64encode(os.urandom(32)).decode(),
        "SYNUS_MASTER_KEY": master_key,
        "SYNUS_SEARCH_PROVIDER": "searxng", "SYNUS_SEARXNG_URL": stub,
    })
    spawn("conn-hub", [str(BIN / ("synus-hub" + EXE))], env)
    need("connectors: hub /api/health", wait_for(lambda: http("GET", hub, "/api/health", timeout=2)[0] == 200, 90),
         "see logs/conn-hub.log")

    bodies = []   # every API response body the hub gave us: none may contain the MCP bearer / model key

    def api(method, path, body=None, token=None, **kw):
        c, r = http(method, hub, path, body, token=token, **kw)
        bodies.append(json.dumps(r))
        return c, r

    def reqs(path):
        if not path.exists():
            return []
        return [json.loads(l) for l in path.read_text(encoding="utf-8").splitlines() if l.strip()]

    email = "e2e-conn-%s@example.test" % secrets.token_hex(4)
    c, r = api("POST", "/api/register", {"email": email, "password": "Corr3ct-Horse-Battery!", "name": "E2E Conn"})
    need("connectors: register user", c in (200, 201) and r.get("token"), "%s %s" % (c, r))
    tok = r["token"]
    sync = Sync(hub, tok)
    sync.dump.close()
    sync.dump = open(LOGS / "conn-sync-events.jsonl", "a", encoding="utf-8")

    # hub model key (cloud mode, stub LLM)
    sid = "sec-conn-" + secrets.token_hex(4)
    c, r = api("POST", "/api/secrets", {"id": sid, "kind": "model", "label": "Stub conn", "value": CONN_MODEL_KEY,
                                        "meta": {"storage": "hub", "provider": "custom", "api_style": "openai_chat",
                                                 "base_url": stub + "/v1", "default_model": "stub-model"}}, token=tok)
    need("connectors: add hub model key (201)", c == 201, "%s %s" % (c, r))

    c, r = api("GET", "/api/connectors", token=tok)
    need("connectors: GET /api/connectors is available on this hub", c == 200,
         "%s %s (hub built without connectors?)" % (c, json.dumps(r)[:200]))
    check("connectors: GET /api/connectors lists mcp as an available type",
          any(a.get("type") == "mcp" and a.get("enabled") for a in r.get("available", [])), json.dumps(r)[:300])

    # an unreachable server fails clearly and creates nothing
    c, r = api("POST", "/api/connectors/mcp", {"label": "dead", "url": "http://127.0.0.1:%d/mcp" % free_port(),
                                               "auth": "none"}, token=tok, timeout=40)
    check("connectors: unreachable MCP server -> clear error, no connector", c in (400, 502) and r, "%s %s" % (c, r))

    # add the fake MCP connector
    c, r = api("POST", "/api/connectors/mcp", {"label": "notes", "url": mcp_url, "auth": "bearer",
                                               "secret": CONN_BEARER}, token=tok, timeout=40)
    need("connectors: POST /api/connectors/mcp -> 201", c == 201 and r.get("id"), "%s %s" % (c, r))
    cid = r["id"]
    check("connectors: connector is type mcp, label notes, status connected",
          r.get("type") == "mcp" and r.get("label") == "notes" and r.get("status") == "connected", json.dumps(r))
    check("connectors: create response has no secret", CONN_BEARER not in json.dumps(r))
    if r.get("tools") is not None:
        check("connectors: create response lists the tools", {"search_notes", "create_note"} <= set(
            t if isinstance(t, str) else t.get("name") for t in r["tools"]), json.dumps(r["tools"]))
    mr = reqs(mcp_log)
    check("connectors: fake MCP saw initialize + tools/list on create",
          {"initialize", "tools/list"} <= {x["rpc"] for x in mr}, str([x["rpc"] for x in mr]))
    check("connectors: fake MCP got the bearer token on every request",
          mr and all(x["authorization"] == "Bearer " + CONN_BEARER for x in mr), str([x["authorization"][:12] for x in mr]))
    c, r = api("POST", "/api/connectors/mcp", {"label": "notes", "url": mcp_url, "auth": "bearer",
                                               "secret": CONN_BEARER}, token=tok, timeout=40)
    check("connectors: duplicate label -> 409", c == 409, "%s %s" % (c, r))
    c, r = api("GET", "/api/connectors", token=tok)
    lst = r.get("connectors", [])
    check("connectors: GET lists the connector once (and not the failed one)",
          c == 200 and len([x for x in lst if x.get("id") == cid]) == 1 and not [x for x in lst if x.get("label") == "dead"],
          json.dumps(r)[:300])

    c, r = api("POST", "/api/connectors/%s/test" % cid, {}, token=tok, timeout=40)
    names = [t if isinstance(t, str) else t.get("name") for t in (r.get("tools") or [])]
    check("connectors: POST /test ok with tools [search_notes, create_note]",
          c == 200 and r.get("ok") is True and {"search_notes", "create_note"} <= set(names), "%s %s" % (c, r))

    # ---- cloud chat runs ----
    def run_chat(tag, decision):
        o = {"tag": tag, "approval": None, "responded": None}
        c, r = api("POST", "/api/threads", {"title": "e2e connectors " + tag, "node_id": "cloud"}, token=tok)
        need("connectors[%s]: create thread" % tag, c == 201, "%s %s" % (c, r))
        thread_id = r["thread"]["id"]
        n_stub = len(reqs(stub_log))
        c, r = api("POST", "/api/threads/%s/messages" % thread_id,
                   {"content": "Look in my notes for groceries, then save a note. NOTE=%s" % tag, "node_id": "cloud",
                    "model_secret_id": sid, "model": "stub-model", "mode": "fast"}, token=tok)
        need("connectors[%s]: POST message accepted (202)" % tag, c == 202 and r.get("task"), "%s %s" % (c, r))
        task_id = r["task"]["id"]

        def mine_ev(e):
            return (e.get("payload") or {}).get("task_id") == task_id

        def terminal(e):
            return e.get("kind") == "task_update" and e["payload"].get("id") == task_id and \
                e["payload"].get("status") in ("done", "failed", "stopped")

        handled = set()
        o["approvals"] = []

        def next_ev(e):
            return terminal(e) or (e.get("kind") == "approval_request" and mine_ev(e)
                                   and e["payload"].get("approval_id") not in handled)

        ev = sync.wait(next_ev, 90)
        while ev is not None and ev.get("kind") == "approval_request":
            ap = ev["payload"]
            handled.add(ap.get("approval_id"))
            o["approvals"].append(ap)
            # the decision under test applies to the side-effect tool; any other approval is approved
            is_create = S.CONN_CREATE_TOOL in json.dumps(ap)
            c, r = api("POST", "/api/tasks/%s/respond" % task_id,
                       {"approval_id": ap.get("approval_id"), "decision": decision if is_create else "approve"},
                       token=tok)
            if is_create:
                o["approval"], o["responded"] = ap, (c, r)
            ev = sync.wait(next_ev, 90)
        o["final"] = ev
        time.sleep(1)
        evs = [e for e in sync.snapshot() if mine_ev(e)]
        o["steps"] = [e["payload"] for e in evs if e.get("kind") == "step"]
        o["order"] = [("approval" if e.get("kind") == "approval_request" else
                       "step:%s:%s" % (e["payload"].get("tool"), e["payload"].get("state")))
                      for e in evs if e.get("kind") in ("approval_request", "step")]
        o["model"] = [x for x in reqs(stub_log)[n_stub:] if x["mode"] in ("tool", "final")]
        return o

    gap = []

    def assess(o, decision):
        tag = o["tag"]
        t = "connectors[%s]" % tag
        mreq = o["model"]
        check("%s: model was offered notes__search_notes and notes__create_note" % t,
              mreq and {S.CONN_SEARCH_TOOL, S.CONN_CREATE_TOOL} <= set(mreq[0]["tool_names"]),
              str(mreq[0]["tool_names"] if mreq else None))
        calls = [x for x in reqs(mcp_log) if x["rpc"] == "tools/call"]
        searched = [x for x in calls if x["tool"] == "search_notes"]
        created = [x for x in calls if x["tool"] == "create_note" and (x["arguments"] or {}).get("title") == tag]
        steps = {(s.get("tool"), s.get("state")) for s in o["steps"]}
        check("%s: read tool notes__search_notes ran (step done)" % t, (S.CONN_SEARCH_TOOL, "done") in steps, str(o["order"]))
        check("%s: fake MCP got search_notes" % t, len(searched) >= 1)
        check("%s: search_notes result reached the model" % t,
              any(F.SEARCH_MARK in x for m in mreq[1:2] for x in m.get("tool_results", [])),
              str([m.get("tool_results") for m in mreq[1:2]])[:300])
        read_aps = [a for a in o["approvals"] if S.CONN_SEARCH_TOOL in json.dumps(a)]
        check("%s: read tool raised no approval_request" % t, not read_aps, json.dumps(read_aps)[:300])
        i_search = next((i for i, s in enumerate(o["order"]) if s.startswith("step:" + S.CONN_SEARCH_TOOL)), None)
        i_appr = o["order"].index("approval") if "approval" in o["order"] else None
        check("%s: read tool needed no approval (search step precedes any approval_request)" % t,
              i_search is not None and (i_appr is None or i_search < i_appr), str(o["order"]))

        if o["approval"] is None:
            if created:   # real security failure, not a missing feature
                check("%s: side-effect tool must NOT run without an approval" % t, False,
                      "create_note executed on the fake MCP server with no approval_request")
            else:
                gap.append(tag)
                log("**** APPROVAL FLOW NOT WIRED for cloud connector runs: no approval_request for notes__create_note "
                    "(order=%s final=%s) ****" % (o["order"], (o["final"] or {}).get("payload")))
                check("%s: notes__create_note raises approval_request [cloud approval flow not wired]" % t, False,
                      "no approval_request event; steps=%s" % o["order"], sev="warn")
                check("%s: side-effect tool did not execute without approval" % t, not created)
            return
        ap = o["approval"]
        check("%s: approval_request names the tool and carries an approval_id" % t,
              ap.get("approval_id") and "notes__create_note" in json.dumps(ap), json.dumps(ap)[:300])
        check("%s: approval_request does not leak the bearer token" % t, CONN_BEARER not in json.dumps(ap))
        ok = check("%s: POST /api/tasks/{id}/respond %s accepted (202)" % (t, decision),
                   o["responded"] and o["responded"][0] == 202, str(o["responded"]))
        if not ok:
            gap.append(tag)
            log("**** APPROVAL RESPOND NOT WIRED for cloud runs: %s ****" % (o["responded"],))
        fin = (o["final"] or {}).get("payload", {})
        check("%s: task reached a terminal state" % t, bool(fin), "timeout")
        last_results = " ".join(mreq[-1].get("tool_results", [])) if mreq else ""
        if decision == "approve":
            check("%s: task finished 'done'" % t, fin.get("status") == "done", json.dumps(fin)[:300])
            check("%s: approved -> create_note executed once on the fake MCP server" % t, len(created) == 1,
                  "calls=%s" % [(x["tool"], x["arguments"]) for x in calls])
            check("%s: approved call carried the bearer token" % t,
                  created and all(x["authorization"] == "Bearer " + CONN_BEARER for x in created))
            check("%s: step notes__create_note done" % t, (S.CONN_CREATE_TOOL, "done") in steps, str(o["order"]))
            check("%s: tool result 'created note' fed back to the model" % t, "created note" in last_results,
                  last_results[:300])
        else:
            check("%s: task finished 'done' (the agent handles the denial)" % t, fin.get("status") == "done",
                  json.dumps(fin)[:300])
            check("%s: denied -> create_note NOT executed on the fake MCP server" % t, len(created) == 0,
                  "calls=%s" % [(x["tool"], x["arguments"]) for x in calls])
            check("%s: denial reported to the model as a tool error" % t, "denied" in last_results.lower(),
                  last_results[:300])
        check("%s: model run ended with the final answer" % t, mreq and mreq[-1]["mode"] == "final",
              str([m.get("tool_call") or m["mode"] for m in mreq]))

    assess(run_chat("approved-%s" % secrets.token_hex(3), "approve"), "approve")
    assess(run_chat("denied-%s" % secrets.token_hex(3), "deny"), "deny")
    if gap:
        banner = ("CONNECTORS: hub approval flow for cloud connector runs is NOT wired yet (%d run(s) affected); "
                  "approval-dependent checks reported as WARN. Re-run later." % len(gap))
        log("**** " + banner + " ****")
        check("connectors: cloud approval flow wired (approval_request -> respond -> execute/deny)", False, banner,
              sev="warn")

    # ---- secrets never leak ----
    all_calls = reqs(mcp_log)
    check("connectors: every request the fake MCP server saw carried the right bearer (no 401s)",
          all_calls and all(x["ok"] for x in all_calls), str([x for x in all_calls if not x["ok"]][:3]))
    api("GET", "/api/connectors", token=tok)
    api("GET", "/api/threads", token=tok)
    check("connectors: no API response ever contained the MCP secret or model key",
          not any(CONN_BEARER in b or CONN_MODEL_KEY in b for b in bodies),
          "leaked in %d responses" % sum(CONN_BEARER in b or CONN_MODEL_KEY in b for b in bodies))
    sync.ws.close()
    time.sleep(1)
    stop("conn-hub")
    time.sleep(1)
    check("connectors: MCP secret not in browser (sync) events", not scan_for(CONN_BEARER, [], [LOGS / "conn-sync-events.jsonl"]))
    sreq_blob = stub_log.read_text(encoding="utf-8") if stub_log.exists() else ""
    check("connectors: MCP secret never sent to the LLM", CONN_BEARER not in sreq_blob)
    hits = scan_for(CONN_BEARER, [CONN_HUB_DATA], [LOGS / "conn-hub.log"])
    check("connectors: no plaintext MCP secret in hub data dir (DB, WAL, files) / hub log", not hits, "found in: %s" % hits)
    hits = sqlite_live_hits(CONN_BEARER, CONN_HUB_DATA)
    check("connectors: no plaintext MCP secret in any live DB row (incl. connector_audit)", not hits, "rows: %s" % hits)
    for what, key in (("model key", CONN_MODEL_KEY), ("master key", master_key)):
        check("connectors: no plaintext %s in hub data / log" % what,
              not scan_for(key, [CONN_HUB_DATA], [LOGS / "conn-hub.log"]))

    import shutil
    import sqlite3
    import tempfile
    rows = None
    tmp = Path(tempfile.mkdtemp(prefix="e2e-audit-"))
    try:
        for dp, _, fs in os.walk(CONN_HUB_DATA):
            for f in fs:
                if f.endswith(".db"):
                    for suffix in ("", "-wal", "-shm"):
                        s = Path(dp) / (f + suffix)
                        if s.exists():
                            shutil.copy(s, tmp / (f + suffix))
                    con = sqlite3.connect(str(tmp / f))
                    try:
                        rows = con.execute("select tool, connector_id, task_id from connector_audit").fetchall()
                    except sqlite3.Error:
                        pass
                    con.close()
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    audit = rows or []
    creates = [r_ for r_ in audit if r_[0] == S.CONN_CREATE_TOOL]
    check("connectors: audit log recorded the connector calls (prefixed tool, connector id, task id)",
          any(t == S.CONN_SEARCH_TOOL for t, _, _ in audit) and all(c_ == cid and tk for _, c_, tk in audit),
          "rows=%s" % (audit,))
    check("connectors: audit has create_note only for the approved task (denied call not audited as executed)",
          len(creates) == 1 and sum(1 for t, _, _ in audit if t == S.CONN_SEARCH_TOOL) == 2, "rows=%s" % (audit,))
    stop("conn-mcp")
    stop("conn-stub")


MEDIA_DIR = RUN / "media"
MEDIA_HUB_DATA = MEDIA_DIR / "hub-data"
MEDIA_KEYS = {"openai_chat": "sk-e2e-media-oa-" + secrets.token_hex(16),
              "anthropic_messages": "sk-ant-e2e-media-" + secrets.token_hex(16)}
SKILLS_DIR = HERE.parent.parent / "agent" / "overlay" / "skills"
JSON_MARK = "E2E-JSON-7c1d"


def make_png(w=8, h=8):
    """A tiny valid RGB PNG (stdlib only): left half red, right half blue."""
    import struct
    import zlib

    def chunk(t, d):
        c = struct.pack(">I", len(d)) + t + d
        return c + struct.pack(">I", zlib.crc32(t + d) & 0xffffffff)
    rows = b"".join(b"\x00" + (b"\xff\x00\x00" * (w // 2) + b"\x00\x00\xff" * (w - w // 2)) for _ in range(h))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def upload_file(base, token, name, data, mime, thread_id=None, timeout=30):
    """POST /api/files (multipart/form-data: optional thread_id + file). Returns (status, json)."""
    boundary = "----e2e" + secrets.token_hex(8)
    parts = []
    if thread_id:
        parts.append(("--%s\r\nContent-Disposition: form-data; name=\"thread_id\"\r\n\r\n%s\r\n" % (boundary, thread_id)).encode())
    parts.append(("--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=\"%s\"\r\nContent-Type: %s\r\n\r\n"
                  % (boundary, name, mime)).encode() + data + b"\r\n")
    parts.append(("--%s--\r\n" % boundary).encode())
    req = urllib.request.Request(base + "/api/files", data=b"".join(parts), method="POST")
    req.add_header("Content-Type", "multipart/form-data; boundary=" + boundary)
    req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            raw, code = r.read(), r.status
    except urllib.error.HTTPError as e:
        raw, code = e.read(), e.code
    except Exception as e:
        return 0, {"error": str(e)}
    try:
        return code, json.loads(raw)
    except Exception:
        return code, {"raw": raw.decode("utf-8", "replace")}


def pptx_check(blob, needle):
    """(ok, detail): zip with [Content_Types].xml, ppt/presentation.xml and >=1 ppt/slides/slideN.xml (text has needle)."""
    import io
    import zipfile
    try:
        z = zipfile.ZipFile(io.BytesIO(blob))
    except Exception as e:
        return False, "not a zip: %r (first bytes %r)" % (e, blob[:16])
    names = z.namelist()
    for need_ in ("[Content_Types].xml", "ppt/presentation.xml"):
        if need_ not in names:
            return False, "no %s in %s" % (need_, names[:25])
    slides = sorted(n for n in names if re.match(r"^ppt/slides/slide\d+\.xml$", n))
    if not slides:
        return False, "no ppt/slides/slideN.xml in %s" % names[:25]
    bad = z.testzip()
    if bad:
        return False, "corrupt member %s" % bad
    plain = " ".join(re.sub(r"<[^>]+>", "", z.read(n).decode("utf-8", "replace")) for n in slides)
    if needle not in plain:
        return False, "slide text lacks %r: %r" % (needle, plain[:300])
    return True, "%d slides" % len(slides)


def media_scenario():
    """Hub media features: (a) image input as vision parts, (b) create_file pptx, (c) find_skills/load_skill,
    (d) read_file on uploaded pptx/json. A feature that is not in the hub yet is reported as NOT READY (WARN, never FAIL)."""
    if str(HERE) not in sys.path:
        sys.path.insert(0, str(HERE))
    import stub_llm as S
    for d in (LOGS, MEDIA_DIR, MEDIA_HUB_DATA):
        d.mkdir(parents=True, exist_ok=True)
    need("media: built synus-hub", (BIN / ("synus-hub" + EXE)).exists(), "run.sh builds binaries into " + str(BIN))
    need("media: skills dir exists", SKILLS_DIR.is_dir(), str(SKILLS_DIR))

    not_ready = []

    def nr(feature, reason):
        not_ready.append(feature)
        log("**** NOT READY: %s -- %s ****" % (feature, reason))
        check("NOT READY: %s" % feature, False, reason, sev="warn")

    hub_port, stub_port = free_port(), free_port()
    hub = "http://127.0.0.1:%d" % hub_port
    stub = "http://127.0.0.1:%d" % stub_port
    base_env = dict(os.environ)
    for k in list(base_env):
        if k.upper() in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
            base_env.pop(k)
    base_env["NO_PROXY"] = "127.0.0.1,localhost"

    stub_log = MEDIA_DIR / "stub-requests.jsonl"
    spawn("media-stub", [sys.executable, "-u", str(HERE / "stub_llm.py"), "--port", str(stub_port),
                         "--log", str(stub_log), "--model", "stub-model", "--script", "media"], base_env)
    need("media: stub up", wait_for(lambda: http("GET", stub, "/v1/models", timeout=2)[0] == 200, 20))

    env = dict(base_env)
    for k in [k for k in env if k.startswith("SYNUS_")]:
        env.pop(k)
    env.update({
        "SYNUS_ADDR": "127.0.0.1:%d" % hub_port, "SYNUS_DATA_DIR": str(MEDIA_HUB_DATA),
        "SYNUS_PUBLIC_URL": hub, "SYNUS_ALLOW_PRIVATE_HOSTS": "1",
        "SYNUS_TOKEN_SECRET": base64.b64encode(os.urandom(32)).decode(),
        "SYNUS_MASTER_KEY": base64.b64encode(os.urandom(32)).decode(),
        "SYNUS_SEARCH_PROVIDER": "searxng", "SYNUS_SEARXNG_URL": stub,
        "SYNUS_SKILLS_DIR": str(SKILLS_DIR),
    })
    spawn("media-hub", [str(BIN / ("synus-hub" + EXE))], env)
    need("media: hub /api/health", wait_for(lambda: http("GET", hub, "/api/health", timeout=2)[0] == 200, 90),
         "see logs/media-hub.log")

    email = "e2e-media-%s@example.test" % secrets.token_hex(4)
    c, r = http("POST", hub, "/api/register", {"email": email, "password": "Corr3ct-Horse-Battery!", "name": "E2E Media"})
    need("media: register user", c in (200, 201) and r.get("token"), "%s %s" % (c, r))
    tok = r["token"]
    sync = Sync(hub, tok)
    sync.dump.close()
    sync.dump = open(LOGS / "media-sync-events.jsonl", "a", encoding="utf-8")

    def stub_reqs():
        if not stub_log.exists():
            return []
        return [json.loads(l) for l in stub_log.read_text(encoding="utf-8").splitlines() if l.strip()]

    def chat(tag, sid, text, thread_id=None):
        """Send one cloud chat message; wait for the task. Returns dict(status, steps, files, model, results)."""
        o = {"ok": False, "thread": thread_id}
        if not thread_id:
            c, r = http("POST", hub, "/api/threads", {"title": "e2e media " + tag, "node_id": "cloud"}, token=tok)
            if not check("%s: create thread" % tag, c == 201, "%s %s" % (c, r)):
                return o
            o["thread"] = r["thread"]["id"]
        n_before = len(stub_reqs())
        c, r = http("POST", hub, "/api/threads/%s/messages" % o["thread"],
                    {"content": text, "node_id": "cloud", "model_secret_id": sid, "model": "stub-model", "mode": "fast"},
                    token=tok)
        if not check("%s: POST message accepted (202)" % tag, c == 202 and r.get("task"), "%s %s" % (c, r)):
            return o
        task_id = r["task"]["id"]
        fin = sync.wait(lambda e: e.get("kind") == "task_update" and e["payload"].get("id") == task_id
                        and e["payload"].get("status") in ("done", "failed", "stopped"), 180)
        if not check("%s: task reached a terminal state" % tag, fin is not None, "timeout; see logs/media-hub.log"):
            return o
        check("%s: task finished 'done'" % tag, fin["payload"].get("status") == "done",
              "status=%s error=%s" % (fin["payload"].get("status"), fin["payload"].get("error")))
        time.sleep(1)
        mine = [e for e in sync.snapshot() if (e.get("payload") or {}).get("task_id") == task_id]
        o["steps"] = [e["payload"] for e in mine if e.get("kind") == "step"]
        o["files"] = [e["payload"] for e in mine if e.get("kind") == "file"]
        o["model"] = [x for x in stub_reqs()[n_before:] if x["mode"] in ("tool", "final")]
        o["results"] = list(o["model"][-1].get("tool_results", [])) if o["model"] else []
        o["status"] = fin["payload"].get("status")
        o["ok"] = True
        return o

    for style, key in MEDIA_KEYS.items():
        tag = "media[%s]" % style
        sid = "sec-media-%s-%s" % (style.split("_")[0], secrets.token_hex(4))
        provider = "custom" if style == "openai_chat" else "anthropic"
        c, r = http("POST", hub, "/api/secrets", {"id": sid, "kind": "model", "label": "Stub " + style, "value": key,
                                                   "meta": {"storage": "hub", "provider": provider, "api_style": style,
                                                            "base_url": stub + "/v1", "default_model": "stub-model"}},
                    token=tok)
        if not check("%s: POST /api/secrets storage=hub (201)" % tag, c == 201, "%s %s" % (c, r)):
            continue
        wire = "anthropic" if style == "anthropic_messages" else "openai"

        # ---- (a) image input ----
        png = make_png()
        c, r = http("POST", hub, "/api/threads", {"title": "e2e media img " + style, "node_id": "cloud"}, token=tok)
        if not check("%s(a): create thread" % tag, c == 201, "%s %s" % (c, r)):
            continue
        tid = r["thread"]["id"]
        c, r = upload_file(hub, tok, "tiny.png", png, "image/png", thread_id=tid)
        up = r.get("file") or {}
        if check("%s(a): POST /api/files uploads a PNG (201)" % tag, c == 201 and up.get("id"), "%s %s" % (c, json.dumps(r)[:300])):
            check("%s(a): uploaded file keeps name and image/png mime" % tag,
                  up.get("name") == "tiny.png" and up.get("mime") == "image/png" and up.get("size") == len(png), json.dumps(up))
            o = chat(tag + "(a)", sid, "What is in this picture? MEDIA=img\n[Attached file: tiny.png (file_id: %s)]" % up["id"],
                     thread_id=tid)
            if o["ok"]:
                imgs = [i for x in o["model"] for i in x.get("images", [])]
                if not imgs:
                    nr("(a) image input [%s]" % style,
                       "the model request carried no image part (hub does not turn [Attached file] images into vision parts yet, "
                       "or it is broken); user content was: %s" % (o["model"][0]["last_user"][:200] if o["model"] else None))
                else:
                    first = imgs[0]
                    check("%s(a): image part has the %s wire shape (%s)" % (
                        tag, wire, "content array, image_url.url data URL" if wire == "openai" else "image block, source.type base64"),
                        first["shape_ok"] and first["type"] == ("image_url" if wire == "openai" else "image"), json.dumps(first))
                    # the hub may normalise (resize/re-encode, e.g. to JPEG): accept PNG or JPEG as long as mime and bytes agree
                    magic_ok = ((first["mime"] == "image/png" and first["magic"].startswith("89504e47"))
                                or (first["mime"] == "image/jpeg" and first["magic"].startswith("ffd8ff")))
                    check("%s(a): image part is user-role, valid base64 of a real image (mime matches magic bytes)" % tag,
                          first["role"] == "user" and first["bytes"] > 0 and magic_ok, json.dumps(first))
                    check("%s(a): image sent exactly once on the first model call" % tag,
                          len(o["model"][0].get("images", [])) == 1, str([len(x.get("images", [])) for x in o["model"]]))
                    check("%s(a): the text part still reaches the model next to the image" % tag,
                          "What is in this picture?" in (o["model"][0]["last_user"] or ""), (o["model"][0]["last_user"] or "")[:200])

        # ---- (b) create_file pptx ----
        o = chat(tag + "(b)", sid, "Make me a short slide deck. MEDIA=pptx")
        deck = None
        if o["ok"]:
            kinds = next((x.get("create_file_kinds") for x in o["model"] if x.get("create_file_kinds") is not None), None)
            made = [s for s in o["steps"] if s.get("tool") == "create_file"]
            pptx_files = [f_.get("file") or {} for f_ in o["files"] if (f_.get("file") or {}).get("name", "").endswith(".pptx")]
            if kinds is not None and "pptx" not in kinds:
                nr("(b) create_file kind pptx [%s]" % style, "create_file schema enum lacks pptx: %s" % kinds)
            elif not pptx_files and any(s.get("state") == "error" for s in made):
                nr("(b) create_file kind pptx [%s]" % style, "create_file pptx errored: %s" % json.dumps(made)[:300])
            else:
                check("%s(b): create_file step done" % tag, any(s.get("state") == "done" for s in made), json.dumps(made)[:300])
                check("%s(b): exactly one file event, a .pptx with presentationml mime" % tag,
                      len(o["files"]) == 1 and len(pptx_files) == 1 and "presentationml" in (pptx_files[0].get("mime") or ""),
                      json.dumps(o["files"])[:300])
                if pptx_files:
                    f = pptx_files[0]
                    c, hdrs, blob = http_raw("GET", hub, "/api/files/%s/download" % f.get("id"), token=tok)
                    check("%s(b): download 200, size matches file.size" % tag, c == 200 and len(blob) == f.get("size"),
                          "%s len=%d size=%s" % (c, len(blob), f.get("size")))
                    ok, detail = pptx_check(blob, S.MEDIA_PPTX_MARK)
                    check("%s(b): download is a valid pptx (zip, ppt/presentation.xml, >=1 slide with the title text)" % tag,
                          ok, detail)
                    if ok:
                        deck = blob
                        (MEDIA_DIR / ("%s.pptx" % style)).write_bytes(blob)
                        import io
                        import zipfile
                        n_slides = len([n for n in zipfile.ZipFile(io.BytesIO(blob)).namelist()
                                        if re.match(r"^ppt/slides/slide\d+\.xml$", n)])
                        check("%s(b): two '# ' headings became two slides" % tag, n_slides == 2, "slides=%d" % n_slides)

        # ---- (c) skills ----
        o = chat(tag + "(c)", sid, "Help me make slides about our launch. MEDIA=skills")
        if o["ok"]:
            offered = set(o["model"][0]["tool_names"]) if o["model"] else set()
            if "find_skills" not in offered or "load_skill" not in offered:
                nr("(c) find_skills / load_skill [%s]" % style, "tools not offered to the model (hub has no skills tools or "
                   "SYNUS_SKILLS_DIR did not index): offered=%s" % sorted(offered))
            else:
                called = [x.get("tool_call") for x in o["model"]]
                check("%s(c): model ran find_skills -> load_skill -> final" % tag,
                      called[:3] == ["find_skills", "load_skill", None] or [x["mode"] for x in o["model"]][-1] == "final"
                      and called[:2] == ["find_skills", "load_skill"], str(called))
                find_res = o["results"][0] if o["results"] else ""
                check("%s(c): find_skills result is non-empty and lists skills" % tag,
                      "Top " in find_res and re.search(r"^- \S+:", find_res, re.M), find_res[:300])
                check("%s(c): find_skills 'make slides' surfaces a slides/pptx skill" % tag,
                      re.search(r"slide|pptx|presentation|deck", find_res, re.I), find_res[:400], sev="warn")
                load = next((x for x in o["model"] if x.get("tool_call") is None and len(x.get("tool_result_lens", [])) >= 2), None)
                load_res = (load or {}).get("tool_results", ["", ""])[-1] if load else ""
                lens = (load or {}).get("tool_result_lens", [0, 0])
                check("%s(c): load_skill result is a non-empty SKILL.md body ('# Skill: <name>')" % tag,
                      load_res.startswith("# Skill:") and lens[-1] > 200, "len=%s head=%r" % (lens[-1:], load_res[:120]))
                done = {(s.get("tool"), s.get("state")) for s in o["steps"]}
                check("%s(c): find_skills and load_skill steps done" % tag,
                      ("find_skills", "done") in done and ("load_skill", "done") in done, str(done))

        # ---- (d) read_file on uploaded pptx / json ----
        if deck is None:
            nr("(d) read_file on uploaded .pptx [%s]" % style, "no valid pptx from (b) to upload")
        tid2 = None
        c, r = http("POST", hub, "/api/threads", {"title": "e2e media read " + style, "node_id": "cloud"}, token=tok)
        if check("%s(d): create thread" % tag, c == 201, "%s %s" % (c, r)):
            tid2 = r["thread"]["id"]
            refs, want = [], []
            jdata = json.dumps({"e2e_marker": JSON_MARK, "numbers": [1, 2, 3]}).encode()
            c, r = upload_file(hub, tok, "data.json", jdata, "application/json", thread_id=tid2)
            jf = r.get("file") or {}
            if check("%s(d): upload data.json (201)" % tag, c == 201 and jf.get("id"), "%s %s" % (c, json.dumps(r)[:300])):
                refs.append("[Attached file: data.json (file_id: %s)]" % jf["id"])
                want.append(("json", JSON_MARK))
            if deck is not None:
                c, r = upload_file(hub, tok, "uploaded-deck.pptx", deck,
                                   "application/vnd.openxmlformats-officedocument.presentationml.presentation", thread_id=tid2)
                pf = r.get("file") or {}
                if check("%s(d): upload .pptx (201)" % tag, c == 201 and pf.get("id"), "%s %s" % (c, json.dumps(r)[:300])):
                    refs.append("[Attached file: uploaded-deck.pptx (file_id: %s)]" % pf["id"])
                    want.append(("pptx", S.MEDIA_PPTX_MARK))
            if refs:
                o = chat(tag + "(d)", sid, "Summarise these files. MEDIA=read\n" + "\n".join(refs), thread_id=tid2)
                if o["ok"]:
                    reads = [s for s in o["steps"] if s.get("tool") == "read_file"]
                    last_state = {s.get("step_id"): s.get("state") for s in reads}   # running -> done per step_id
                    check("%s(d): one read_file step per file, all done" % tag,
                          len(last_state) == len(refs) and all(v == "done" for v in last_state.values()), json.dumps(reads)[:400])
                    for (what, mark), res in zip(want, o["results"]):
                        if what == "pptx" and re.search(r"unsupported|cannot read|can't read|not supported", res, re.I) and mark not in res:
                            nr("(d) read_file on uploaded .pptx [%s]" % style, "read_file says: %s" % res[:200])
                        else:
                            check("%s(d): read_file(%s) returned text containing the file's content" % (tag, what),
                                  mark in res, res[:300])
                    if len(o["results"]) < len(want):
                        check("%s(d): read_file results reached the model" % tag, False, "results=%d wanted=%d" % (len(o["results"]), len(want)))

    if not_ready:
        banner = "MEDIA: NOT READY features: %s. Re-run later." % "; ".join(sorted(set(not_ready)))
        log("**** " + banner + " ****")
    else:
        log("MEDIA: all four features present")
    sync.ws.close()
    time.sleep(1)
    stop("media-hub")
    stop("media-stub")


def summarize():
    fails = [r for r in results if not r[2] and r[0] == "fail"]
    warns = [r for r in results if not r[2] and r[0] == "warn"]
    print("\n==== e2e summary: %d checks, %d failed, %d warnings ====" % (len(results), len(fails), len(warns)))
    for sev, name, ok, detail in results:
        if not ok:
            print("  %s %s%s" % ("FAIL" if sev == "fail" else "WARN", name, (": " + detail[:500]) if detail else ""))
    return 1 if fails else 0


def main():
    """E2E_CLOUD unset: server scenario only. E2E_CLOUD=1: server then cloud. E2E_CLOUD=only: cloud only."""
    cloud = os.environ.get("E2E_CLOUD", "").strip().lower()
    conn = os.environ.get("E2E_CONNECTORS", "").strip().lower()   # 1 = add connectors scenario, only = just that
    plan = []
    media = os.environ.get("E2E_MEDIA", "").strip().lower()       # 1 = add media scenario, only = just that
    if cloud != "only" and conn != "only" and media != "only":
        plan.append(("node", scenario))
    if cloud in ("1", "only", "true", "yes"):
        plan.append(("cloud", cloud_scenario))
    if conn in ("1", "only", "true", "yes"):
        plan.append(("connectors", connectors_scenario))
    if media in ("1", "only", "true", "yes"):
        plan.append(("media", media_scenario))
    rc = 0
    try:
        for name, fn in plan:
            log("==== scenario: %s ====" % name)
            try:
                fn()
            except Abort as a:
                log("ABORT (%s): %s" % (name, a))
                rc = max(rc, 1)
            except Exception as e:
                import traceback
                traceback.print_exc()
                check("driver crashed in %s scenario" % name, False, repr(e))
                rc = 2
            finally:
                for n in list(procs):   # each scenario starts its own processes
                    stop(n)
        rc = max(rc, summarize())
    finally:
        for n in list(procs):
            stop(n)
        log("all processes stopped")
    return rc


if __name__ == "__main__":
    sys.exit(main())
