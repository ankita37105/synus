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


WORKAROUNDS = set(filter(None, os.environ.get("E2E_WORKAROUNDS", "").split(",")))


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
    """Opt-in (E2E_WORKAROUNDS=default-provider) patches that get past KNOWN bugs (see FINDINGS.md)
    so the rest of the pipeline can still be exercised. Never on by default."""
    prepare_agent_config()
    if "default-provider" in WORKAROUNDS:
        cfg = SYNUS_HOME / "config.yaml"
        txt = cfg.read_text(encoding="utf-8")
        m = re.search(r"^\s+(synus-[0-9a-f]+):\s*$", txt, re.M)
        if m and 'provider: "custom:%s"' % m.group(1) not in txt:
            txt = re.sub(r'^(\s+)provider: ""', r'\1provider: "custom:%s"' % m.group(1), txt, count=1, flags=re.M)
            txt = re.sub(r'^(\s+)default: ""', r'\1default: "stub-model"', txt, count=1, flags=re.M)
            cfg.write_text(txt, encoding="utf-8")
            log("workaround default-provider: model.provider -> custom:%s" % m.group(1))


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
        "SYNUS_TOKEN_SECRET": base64.b64encode(os.urandom(32)).decode(),
    })
    spawn("hub", [str(BIN / ("synus-hub" + EXE))], env)
    need("hub /api/health", wait_for(lambda: http("GET", hub, "/api/health", timeout=2)[0] == 200, 30),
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
        "SYNUS_OVERLAY_DIR": to_msys(AGENT_REPO / "overlay"), "SYNUS_APPROVAL_MODE": "off",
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
    lenv.update({"SYNUS_HOME": str(SYNUS_HOME), "SYNUS_JOIN_TOKEN": join_token})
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
          str({x["model"] for x in reqs}))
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
    stop_evt.set()


def summarize():
    fails = [r for r in results if not r[2] and r[0] == "fail"]
    warns = [r for r in results if not r[2] and r[0] == "warn"]
    print("\n==== e2e summary: %d checks, %d failed, %d warnings ====" % (len(results), len(fails), len(warns)))
    for sev, name, ok, detail in results:
        if not ok:
            print("  %s %s%s" % ("FAIL" if sev == "fail" else "WARN", name, (": " + detail[:500]) if detail else ""))
    return 1 if fails else 0


def main():
    try:
        scenario()
        rc = summarize()
    except Abort as a:
        log("ABORT: %s" % a)
        summarize()
        rc = 1
    except Exception as e:
        import traceback
        traceback.print_exc()
        check("driver crashed", False, repr(e))
        summarize()
        rc = 2
    finally:
        for n in list(procs):
            stop(n)
        log("all processes stopped")
    return rc


if __name__ == "__main__":
    sys.exit(main())
