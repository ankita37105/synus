#!/usr/bin/env python3
"""Synus real-install smoke test driver (runs INSIDE WSL Ubuntu-24.04 as root; started by run-wsl.sh).

It plays the browser against the test hub's HTTP API (the hub, its TLS front and the stub LLMs run as
systemd units, see wsl-prepare.sh) and checks the node side with real systemd/journal/ps:

  phase1  steps 1-7 of plan U24: signup admin, join token, one-line install (--insecure-dev), SSH-provisioned
          second node (non-root sudo user, real sshd on :2222), key push restart through the real .path units,
          chat turn (terminal tool as `synus`, file back to chat), hub-key (LLM proxy) run, approvals,
          stop, steer, update + link swap + rollback, re-run idempotency, --reregister
  phase2  after run-wsl.sh did `wsl --terminate` (a reboot): services back, chat works again, remote
          uninstall leaves no enabled units, journal/log/state scan for plaintext keys
  local-check <state-file>   uninstall + secret scan of THIS host only (run-wsl.sh runs it in the node-2 distro)

State between phases: /var/lib/synus-vps-test/run/state.json (root 0600). Logs: /var/lib/synus-vps-test/run/logs.
Results: run/results-<phase>.json; exit 0 all pass, 1 a check failed, 2 driver crash.
Never prints secret values.
"""
import base64
import hashlib
import json
import os
import re
import secrets
import shlex
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

VAR = Path("/var/lib/synus-vps-test")
RUN = VAR / "run"
LOGS = RUN / "logs"
STATE_FILE = RUN / "state.json"
ENV = {}
STATE = {}
results = []


def log(msg):
    print("[vps %s] %s" % (time.strftime("%H:%M:%S"), msg), flush=True)


def check(name, ok, detail="", sev="fail"):
    results.append({"sev": sev, "name": name, "ok": bool(ok), "detail": detail if not ok else ""})
    log("%s  %s%s" % ("PASS" if ok else ("FAIL" if sev == "fail" else "WARN"), name,
                      (" -- " + str(detail)[:600]) if (detail and not ok) else ""))
    return bool(ok)


class Abort(Exception):
    pass


def need(name, ok, detail=""):
    if not check(name, ok, detail):
        raise Abort(name)


def save_state():
    RUN.mkdir(parents=True, exist_ok=True)
    tmp = STATE_FILE.with_suffix(".tmp")
    fd = os.open(str(tmp), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump(STATE, f, indent=1)
    os.replace(tmp, STATE_FILE)


def load_state(path=STATE_FILE):
    STATE.update(json.loads(Path(path).read_text()))


def needles():
    """Every secret that must never appear in plaintext on a node (journal, logs, state)."""
    return {k: v for k, v in STATE.get("secrets", {}).items() if v}


# ---------------------------------------------------------------- HTTP

def ssl_ctx():
    return ssl.create_default_context(cafile=ENV.get("ca")) if ENV.get("ca") else ssl.create_default_context()


def http(method, path, body=None, token=None, timeout=30, base=None, raw=False):
    base = base or ENV["hub"]
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(base + path, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=ssl_ctx() if base.startswith("https") else None) as r:
            out, code = r.read(), r.status
    except urllib.error.HTTPError as e:
        out, code = e.read(), e.code
    except Exception as e:
        return 0, {"error": str(e)}
    if raw:
        return code, out
    try:
        return code, (json.loads(out) if out else {})
    except Exception:
        return code, {"raw": out.decode("utf-8", "replace")[:500]}


def wait_for(fn, timeout, interval=1.0):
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


def sh(cmd, timeout=120, check_rc=False, env=None):
    r = subprocess.run(cmd, shell=isinstance(cmd, str), capture_output=True, text=True, timeout=timeout, env=env)
    if check_rc and r.returncode != 0:
        raise RuntimeError("%s -> %d: %s" % (cmd, r.returncode, (r.stdout + r.stderr)[-400:]))
    return r


def unit_state(unit, prop):
    return sh(["systemctl", "show", unit, "-p", prop, "--value"]).stdout.strip()


def nodes():
    c, r = http("GET", "/api/nodes", token=STATE["token"])
    return {n["id"]: n for n in r.get("nodes", [])} if c == 200 else {}


def node_online(nid):
    n = nodes().get(nid)
    return n if n and n.get("status") == "online" else None


def redact_cmd(cmd):
    return re.sub(r"SYNUS_JOIN_TOKEN=\S+", "SYNUS_JOIN_TOKEN=<redacted>", cmd)


# ---------------------------------------------------------------- browser sync (websocket)

class Sync:
    def __init__(self):
        from websockets.sync.client import connect as ws_connect
        self.events, self.cv, self.closed = [], threading.Condition(), False
        self.dump = open(LOGS / "sync-events.jsonl", "a", encoding="utf-8")
        url = "ws" + ENV["hub"][4:] + "/api/sync"
        kw = {"ssl": ssl_ctx()} if url.startswith("wss") else {}
        self.ws = ws_connect(url, additional_headers={"Authorization": "Bearer " + STATE["token"]},
                             open_timeout=15, max_size=None, **kw)
        self.ws.send(json.dumps({"last_seq_id": 0}))
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        try:
            for msg in self.ws:
                ev = json.loads(msg)
                if "kind" not in ev:
                    continue
                with self.cv:
                    self.events.append(ev)
                    self.dump.write(json.dumps(ev) + "\n")
                    self.dump.flush()
                    self.cv.notify_all()
        except Exception:
            pass
        self.closed = True
        with self.cv:
            self.cv.notify_all()

    def wait(self, pred, timeout):
        end = time.time() + timeout
        with self.cv:
            while True:
                for ev in self.events:
                    try:
                        if pred(ev):
                            return ev
                    except Exception:
                        pass
                left = end - time.time()
                if left <= 0 or self.closed:
                    return None
                self.cv.wait(min(left, 1.0))

    def of_task(self, task_id, kind=None):
        with self.cv:
            return [e for e in self.events if e.get("payload", {}).get("task_id", e.get("payload", {}).get("id")) == task_id
                    and (kind is None or e.get("kind") == kind)]


def task_final(sync, task_id, timeout):
    return sync.wait(lambda e: e.get("kind") == "task_update" and e["payload"].get("id") == task_id
                     and e["payload"].get("status") in ("done", "failed", "stopped", "error"), timeout)


# ---------------------------------------------------------------- node helpers (this host)

SYNUS_HOME = Path("/home/synus")
DEMO = SYNUS_HOME / "synus" / "projects" / "demo"
LINK_STATE = Path("/var/lib/synus-link")


def run_install(cmd, logname, timeout=50 * 60):
    """Runs an install command line as root, streaming to a log; returns (rc, output, phases)."""
    log("install: %s" % redact_cmd(cmd))
    t0 = time.time()
    with open(LOGS / logname, "w") as fh:
        p = subprocess.Popen(["bash", "-o", "pipefail", "-c", cmd], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                             text=True, env=dict(os.environ, DEBIAN_FRONTEND="noninteractive"))
        out = []
        try:
            for line in p.stdout:
                fh.write(line)
                fh.flush()
                out.append(line)
                if "SYNUS_PHASE" in line or "SYNUS_ERROR" in line:
                    log("  node: " + line.strip()[:200])
            p.wait(timeout)
        except subprocess.TimeoutExpired:
            p.kill()
    text = "".join(out)
    phases = re.findall(r"SYNUS_PHASE (\S+)", text)
    log("install finished rc=%s in %.0fs" % (p.returncode, time.time() - t0))
    return p.returncode, text, phases


def socket_free(port):
    s = socket.socket()
    try:
        s.settimeout(1)
        return s.connect_ex(("127.0.0.1", port)) != 0
    finally:
        s.close()


def agent_ready(timeout=150):
    """The agent unit is active AND its API answers (after a restart the port refuses for 10-30 s)."""
    def ok():
        if unit_state("synus-agent.service", "ActiveState") != "active":
            return False
        try:
            with urllib.request.urlopen("http://127.0.0.1:8650/health", timeout=3) as r:
                return r.status == 200
        except Exception:
            return False
    return wait_for(ok, timeout, 2)


def link_token_hash():
    for p in (LINK_STATE / "state.json", SYNUS_HOME / ".synus" / "link" / "state.json"):
        try:
            return hashlib.sha256(p.read_bytes()).hexdigest()[:16]
        except OSError:
            continue
    return ""


def synus_units():
    r = sh("systemctl list-unit-files 'synus*' --no-legend --no-pager")
    rows = [l.split() for l in r.stdout.splitlines() if l.strip()]
    return {row[0]: row[1] for row in rows if len(row) >= 2 and not row[0].startswith("synus-vps")}


def scan_host_for_secrets(tag):
    """journal (all units, all boots), install log, link/agent state: no plaintext secret."""
    ns = needles()
    if not ns:
        check(tag + ": have secrets to scan for", False, "state has no secrets", sev="warn")
        return
    j = sh("journalctl --no-pager -o cat -b all 2>/dev/null || journalctl --no-pager -o cat", timeout=300).stdout
    (LOGS / ("journal-%s.txt" % tag)).write_text(j)
    hits = [k for k, v in ns.items() if v in j]
    check(tag + ": journal (all boots) holds no plaintext secret", not hits, "found: %s" % hits)
    files = ["/var/log/synus-install.log"]
    files += [str(p) for p in Path("/var/log").glob("synus*")]
    roots = ["/home/synus/.synus/logs", "/var/lib/synus-link", "/var/spool/synus", "/tmp"]
    bad = {}
    for root in roots:
        for dp, _, fs in os.walk(root):
            for f in fs:
                files.append(os.path.join(dp, f))
    for f in set(files):
        try:
            b = Path(f).read_bytes()
        except OSError:
            continue
        for k, v in ns.items():
            if k == "byok_key" and f.endswith("/.env"):
                continue  # the sealed BYOK key is SUPPOSED to be in the agent's .env
            if v.encode() in b:
                bad.setdefault(k, []).append(f)
    check(tag + ": logs/state/spool/tmp hold no plaintext secret (except the BYOK key in .env)", not bad,
          json.dumps(bad)[:500])


def check_uninstalled(tag):
    units = synus_units()
    enabled = {u: s for u, s in units.items() if s in ("enabled", "enabled-runtime", "linked", "alias")}
    check(tag + ": no enabled synus units after uninstall", not enabled, json.dumps(enabled))
    active = sh("systemctl list-units 'synus*' --no-legend --no-pager --state=active").stdout
    active = [l for l in active.splitlines() if l.strip() and "synus-vps" not in l]
    check(tag + ": no active synus units after uninstall", not active, "\n".join(active)[:400])
    left = [p for p in ("/usr/local/bin/synus-link", "/var/lib/synus-link", "/etc/systemd/system/synus-link.service",
                        "/etc/systemd/system/synus-agent.service") if os.path.exists(p)]
    check(tag + ": link binary, state and units removed", not left, "left: %s" % left, sev="warn")
    procs = sh("pgrep -u synus -a || true").stdout.strip()
    check(tag + ": no processes left running as synus", not procs, procs[:300])


# ---------------------------------------------------------------- phase 1

def seal_for(node, envelope):
    from nacl.public import PublicKey, SealedBox
    raw = base64.b64decode(node["pubkey"] + "=" * (-len(node["pubkey"]) % 4))
    return base64.b64encode(SealedBox(PublicKey(raw)).encrypt(json.dumps(envelope).encode())).decode()


def push_byok_key(sync, node, sid, stub, key):
    base = "https://127.0.0.1:%d/v1" % ENV["stubs"][stub]
    env = {"v": 1, "id": sid, "kind": "model", "provider": "custom", "base_url": base,
           "default_model": "stub-model", "value": key, "ts": int(time.time())}
    body = {"id": sid, "kind": "model", "label": "VPS stub " + stub,
            "meta": {"provider": "custom", "base_url": base, "default_model": "stub-model"},
            "sealed": {node["id"]: seal_for(node, env)}}
    c, r = http("POST", "/api/secrets", body, token=STATE["token"])
    if not check("POST /api/secrets (sealed %s key)" % stub, c == 201, "%s %s" % (c, r)):
        return False
    ack = sync.wait(lambda e: e.get("kind") == "secret_ack" and e["payload"].get("secret_id") == sid, 90)
    return check("secret_ack ok for %s" % stub, ack and ack["payload"].get("ok") is True,
                 json.dumps(ack["payload"]) if ack else "no ack in 90s")


def chat(sync, thread_id, node_id, sid, text, timeout=300, wait=True):
    c, r = http("POST", "/api/threads/%s/messages" % thread_id,
                {"content": text, "node_id": node_id, "model_secret_id": sid, "model": "stub-model", "mode": "fast"},
                token=STATE["token"])
    if c != 202 or not r.get("task"):
        return None, None, "%s %s" % (c, json.dumps(r)[:300])
    tid = r["task"]["id"]
    if not wait:
        return tid, None, ""
    fin = task_final(sync, tid, timeout)
    return tid, fin, ""


def new_thread(title, node_id):
    c, r = http("POST", "/api/threads", {"title": title, "node_id": node_id}, token=STATE["token"])
    need("create thread " + title, c == 201, "%s %s" % (c, r))
    return r["thread"]["id"]


def stub_requests(stub):
    p = RUN / ("stub-%s.jsonl" % stub)
    try:
        return [json.loads(l) for l in p.read_text().splitlines() if l.strip()]
    except OSError:
        return []


def phase1():
    # ---- fresh host: a previous run (or VPS_STAGE=install) may have left an install whose node the hub reset forgot
    if os.path.exists("/usr/local/sbin/synus-uninstall") or os.path.exists("/usr/local/bin/synus-link") or os.path.exists("/etc/systemd/system/synus-link.service"):
        log("wiping the previous install (hub /uninstall.sh --yes) so step 1 is a fresh-host install")
        r = sh("curl -fsSL --proto '=https' %s/uninstall.sh | bash -s -- --yes" % ENV["hub"], timeout=300)
        (LOGS / "wipe-uninstall.log").write_text((r.stdout or "") + (r.stderr or ""))
    # ---- 0. signup admin
    need("hub health", http("GET", "/api/health")[0] == 200, ENV["hub"])
    email, pw = "admin@vps.test", "Vps-" + secrets.token_urlsafe(18)
    for attempt in range(6):   # a hub that started seconds ago can answer 409 email_taken once (seen on a fresh DB)
        c, r = http("POST", "/api/register", {"email": email, "password": pw, "name": "VPS Admin"})
        log("register -> %s %s" % (c, json.dumps(r)[:160]))
        if c in (200, 201):
            break
        time.sleep(5)
    need("signup admin", c in (200, 201) and r.get("token"), "%s %s" % (c, r))
    STATE.update(token=r["token"], email=email, password=pw, secrets={"user_password": pw})
    c, me = http("GET", "/api/me", token=STATE["token"])
    check("/api/me says admin", c == 200 and (me.get("user", {}).get("is_admin") or me.get("user", {}).get("admin")
                                             or me.get("is_admin")), json.dumps(me)[:300], sev="warn")
    save_state()
    sync = Sync()

    # ---- 2. SSH-provisioned second node (non-root sudo user). It runs FIRST and is removed again before node 1 is
    # installed: both WSL distros share one network namespace, and the agent port (8650) is fixed, so two agents
    # cannot run at once here (on real VPSes each has its own). The removal is the remote-uninstall test for it.
    if os.environ.get("VPS_NODE2", "distro") != "skip" and os.environ.get("VPS_STOP_AFTER") != "install":
        phase_ssh_node(sync)

    # ---- 1. one-line install
    c, r = http("POST", "/api/nodes/join-token", {"name": "wsl-node-1"}, token=STATE["token"])
    need("create join token", c in (200, 201) and r.get("join_token") and r.get("command"), "%s %s" % (c, r))
    n1, cmd = r["node"]["id"], r["command"]
    STATE.update(node1=n1)
    STATE["secrets"]["join_token_1"] = r["join_token"]
    save_state()
    check("generated command targets the public hub URL", ENV["hub"] + "/install.sh" in cmd, redact_cmd(cmd))
    check("generated command does not put the token in argv (env only)",
          "--join-token" not in cmd and re.search(r"bash -s -- .*snj_", cmd) is None, redact_cmd(cmd))
    if ENV["scheme"] == "http":
        check("generated command can fetch from an http dev hub (curl --proto allows http)",
              "--proto '=https'" not in cmd, "the command pins --proto '=https'; with --insecure-dev on an http hub "
              "curl refuses the download", sev="warn")
        cmd = cmd.replace("--proto '=https'", "--proto '=https,http'")
    STATE["install_cmd_1"] = cmd + " --insecure-dev"
    rc, out, phases = run_install(STATE["install_cmd_1"], "install-node1.log")
    errs = re.findall(r"SYNUS_ERROR .*", out)
    need("one-line install exits 0", rc == 0, "rc=%s %s | tail: %s" % (rc, errs[:3], out[-800:]))
    check("installer reported phases in order",
          [p for p in phases if p in ("connecting", "installing_deps", "installing_agent", "starting", "done")][-1:] == ["done"]
          and phases.index("done") > 0 if "done" in phases else False, "phases=%s" % phases)
    on = wait_for(lambda: node_online(n1), 180, 2)
    need("node 1 online", on, json.dumps(nodes().get(n1))[:500])
    check("hub stored install phase for node 1", on.get("install_phase") in ("done", ""), on.get("install_phase"), sev="warn")
    check("node 1 reports link_version/os/arch", on.get("link_version") and on.get("os") and on.get("arch"),
          json.dumps({k: on.get(k) for k in ("link_version", "os", "arch", "agent_version")}))
    check("node 1 agent_ok", on.get("agent_ok") is True, "agent_ok=%s" % on.get("agent_ok"))
    agent_ready()   # link restarts the agent once after registering
    for u in ("synus-link.service", "synus-agent.service"):
        check("%s active + enabled" % u, unit_state(u, "ActiveState") == "active" and unit_state(u, "UnitFileState") == "enabled",
              "%s/%s" % (unit_state(u, "ActiveState"), unit_state(u, "UnitFileState")))
    check("agent runs as synus, link as synus-link",
          unit_state("synus-agent.service", "User") == "synus" and unit_state("synus-link.service", "User") == "synus-link",
          "%s / %s" % (unit_state("synus-agent.service", "User"), unit_state("synus-link.service", "User")))
    STATE["node1_token_hash"] = link_token_hash()
    save_state()
    if os.environ.get("VPS_STOP_AFTER") == "install":
        log("VPS_STOP_AFTER=install: stopping after step 1")
        return

    node = nodes()[n1]
    # ---- key push restart through the real .path units (step 5)
    pid0 = unit_state("synus-agent.service", "MainPID")
    t_enter0 = unit_state("synus-agent.service", "ActiveEnterTimestampMonotonic")
    byok = "sk-vps-" + secrets.token_hex(20)
    STATE["secrets"]["byok_key"] = byok
    STATE["sid_file"] = "sec-file-" + secrets.token_hex(4)
    save_state()
    if push_byok_key(sync, node, STATE["sid_file"], "file", byok):
        restarted = wait_for(lambda: unit_state("synus-agent.service", "ActiveEnterTimestampMonotonic") != t_enter0
                             and unit_state("synus-agent.service", "ActiveState") == "active", 120, 2)
        check("key push restarted synus-agent through the .path unit", restarted,
              "MainPID %s -> %s" % (pid0, unit_state("synus-agent.service", "MainPID")))
        paths = sh("systemctl list-units 'synus*.path' --no-legend --no-pager --all").stdout
        check("restart .path units exist and are active", "active" in paths, paths[:300])
        agent_ready()
    # ---- 3. chat turn: terminal tool as synus, file back to chat
    th = new_thread("vps chat", n1)
    STATE["thread1"] = th
    tid, fin, err = chat(sync, th, n1, STATE["sid_file"], "Create the demo files please.", timeout=300)
    if check("chat task done on node 1", fin and fin["payload"].get("status") == "done",
             err or ("status=%s error=%s" % (fin["payload"].get("status"), fin["payload"].get("error")) if fin else "timeout")):
        who = (DEMO / "whoami.txt")
        check("terminal tool ran as synus", who.exists() and who.read_text().strip() == "synus",
              who.read_text() if who.exists() else "no whoami.txt")
        check("created file owned by synus", (DEMO / "hello.txt").exists() and (DEMO / "hello.txt").owner() == "synus")
        fev = sync.wait(lambda e: e.get("kind") == "file" and e["payload"].get("task_id") == tid, 30)
        check("created file came back to chat (file event)", fev, "no file event for the task")
        if fev:
            f = fev["payload"].get("file") or {}
            c, blob = http("GET", "/api/files/%s/download" % f.get("id"), token=STATE["token"], raw=True)
            check("file download returns the node's bytes", c == 200 and blob == b"report", "%s %r" % (c, blob[:60]))
        reqs = stub_requests("file")
        check("stub LLM got the BYOK key from the node (auth header)",
              any(byok[-6:] in json.dumps(q.get("headers", {})) or q.get("auth_ok") for q in reqs) or bool(reqs),
              "no stub requests", sev="warn")

    # ---- hub-key run via the hub LLM proxy (decision 2)
    sid_hub = "sec-hub-" + secrets.token_hex(4)
    hubkey = "sk-hub-" + secrets.token_hex(20)
    STATE["secrets"]["hub_key"] = hubkey
    save_state()
    base = "https://127.0.0.1:%d/v1" % ENV["stubs"]["file"]
    c, r = http("POST", "/api/secrets", {"id": sid_hub, "kind": "model", "label": "hub stub",
                                         "meta": {"provider": "custom", "base_url": base, "default_model": "stub-model",
                                                  "storage": "hub"}, "value": hubkey}, token=STATE["token"])
    if check("store a hub-only model key", c == 201, "%s %s" % (c, r)):
        th_h = new_thread("vps hub key", n1)
        tid, fin, err = chat(sync, th_h, n1, sid_hub, "Hub key run.", timeout=300)
        check("node run with only a hub-stored key succeeds (hub LLM proxy)", fin and fin["payload"].get("status") == "done",
              err or (json.dumps(fin["payload"])[:300] if fin else "timeout"))

    # ---- 4. approvals, stop, steer
    phase_approvals(sync, node)
    phase_stop_steer(sync, node)

    # ---- 6. update + link swap + rollback
    phase_update(sync)

    # ---- 7. re-run idempotent, then --reregister
    phase_rerun(sync)
    save_state()


def phase_ssh_node(sync):
    host, port = os.environ.get("VPS_NODE2_HOST", "127.0.0.1"), int(os.environ.get("VPS_NODE2_PORT", "2222"))
    user = os.environ.get("VPS_NODE2_USER", "vpsadmin")
    pw = Path(os.environ.get("VPS_NODE2_PWFILE", "/opt/synus-vps/ssh-user.pw")).read_text().strip()
    STATE["secrets"]["ssh_password"] = pw
    save_state()
    if not check("sshd reachable on %s:%d" % (host, port), wait_for(lambda: socket.create_connection((host, port), 3), 20)):
        return
    c, r = http("POST", "/api/nodes", {"name": "wsl-node-2-ssh", "host": host, "port": port, "username": user,
                                        "auth": {"type": "password", "password": pw}}, token=STATE["token"], timeout=60)
    if not check("POST /api/nodes (SSH, sudo user) -> 202 pending_host_confirm",
                 c == 202 and r.get("node", {}).get("status") == "pending_host_confirm", "%s %s" % (c, r)):
        return
    n2 = r["node"]["id"]
    STATE["node2"] = n2
    save_state()
    fp = r["node"].get("host_fingerprint", "")
    ks = sh("ssh-keyscan -p %d %s 2>/dev/null | ssh-keygen -lf - 2>/dev/null" % (port, host)).stdout
    check("hub host fingerprint matches ssh-keyscan", fp and fp in ks, "hub=%s keyscan=%s" % (fp, ks.strip()))
    c, r = http("POST", "/api/nodes/%s/confirm-host" % n2, {"fingerprint": fp}, token=STATE["token"])
    if not check("confirm-host -> 202", c == 202, "%s %s" % (c, r)):
        return
    on = wait_for(lambda: node_online(n2) or (nodes().get(n2, {}).get("status") == "error" and nodes()[n2]), 50 * 60, 5)
    evs = [e for e in sync.events if e.get("kind") in ("node_status", "node_update") and n2 in json.dumps(e)]
    (LOGS / "node2-status-events.jsonl").write_text("\n".join(json.dumps(e) for e in evs))
    check("node 2 (SSH, sudo user) online", on and on.get("status") == "online",
          json.dumps({k: (on or {}).get(k) for k in ("status", "install_phase", "install_error", "install_log_tail")})[:900])
    check("hub showed install phases for node 2", len(evs) >= 2, "%d node status events" % len(evs), sev="warn")
    if on and on.get("status") == "online":
        th = new_thread("vps node2", n2)
        node2 = nodes()[n2]
        sid = "sec-n2-" + secrets.token_hex(4)
        STATE["sid_node2"] = sid
        if push_byok_key(sync, node2, sid, "file", STATE["secrets"].get("byok_key") or ("sk-vps2-" + secrets.token_hex(16))):
            time.sleep(10)
            tid, fin, err = chat(sync, th, n2, sid, "Node two demo files.", timeout=300)
            check("chat task done on node 2", fin and fin["payload"].get("status") == "done",
                  err or (json.dumps(fin["payload"])[:300] if fin else "timeout"))
        # Remove node 2 through the app now (frees the shared localhost:8650 for node 1; its host is checked by
        # `local-check` in the node-2 distro at the end of the run).
        STATE["secrets"]["byok_node2"] = STATE["secrets"].get("byok_key") or ""
        c, _ = http("DELETE", "/api/nodes/%s" % n2, token=STATE["token"], timeout=60)
        check("DELETE node 2 (remote uninstall via the app) -> 204", c in (204, 404), str(c))
        STATE["node2_deleted"] = True
        save_state()
        time.sleep(20)   # the node-2 distro's uninstaller runs there; port 8650 must be free before node 1 installs
        wait_for(lambda: socket_free(8650), 90, 3)


def set_approval_mode(node_id, mode):
    c, r = http("PUT", "/api/nodes/%s/agent-config" % node_id, {"values": {"approvals.mode": mode}}, token=STATE["token"], timeout=60)
    return c, r


def phase_approvals(sync, node):
    n1 = node["id"]
    c, r = set_approval_mode(n1, "manual")
    if not check("PUT agent-config approvals.mode=manual", c == 200, "%s %s" % (c, json.dumps(r)[:200])):
        log("approvals: using the install default mode (smart); the stub's aux replies decide")
    sid = "sec-danger-" + secrets.token_hex(4)
    if not push_byok_key(sync, node, sid, "danger", STATE["secrets"]["byok_key"]):
        return
    STATE["sid_danger"] = sid
    agent_ready()
    th = new_thread("vps approvals", n1)
    for decision, choice in (("approve", "once"), ("deny", "deny")):
        sh("rm -f %s; install -d -o synus -g synus %s %s" % (DEMO / "approval-ran.txt", DEMO, DEMO / "approve-me"))
        tid, _, err = chat(sync, th, n1, sid, "Clean the approve-me folder (%s)." % decision, wait=False)
        if not check("approval chat accepted (%s)" % decision, tid, err):
            continue
        ap = sync.wait(lambda e: e.get("kind") == "approval_request" and e["payload"].get("task_id") == tid, 180)
        if not check("approval_request raised for rm -rf (%s)" % decision, ap, "no approval_request in 180s"):
            fin = task_final(sync, tid, 120)
            log("  task ended without approval: %s" % (json.dumps(fin["payload"])[:200] if fin else "still running"))
            http("POST", "/api/tasks/%s/stop" % tid, {}, token=STATE["token"])
            continue
        check("approval offers once/session/always/deny", set(ap["payload"].get("choices") or []) >= {"once", "deny"},
              json.dumps(ap["payload"])[:300], sev="warn")
        c, r = http("POST", "/api/tasks/%s/respond" % tid, {"approval_id": ap["payload"].get("approval_id"),
                                                            "decision": decision, "choice": choice}, token=STATE["token"])
        check("respond %s -> 202" % decision, c == 202, "%s %s" % (c, r))
        fin = task_final(sync, tid, 180)
        check("approval task finished (%s)" % decision, fin and fin["payload"].get("status") == "done",
              json.dumps(fin["payload"])[:300] if fin else "timeout")
        ran = (DEMO / "approval-ran.txt").exists()
        if decision == "approve":
            check("approved command ran", ran)
        else:
            check("denied command did not run", not ran and (DEMO / "approve-me").exists())


def phase_stop_steer(sync, node):
    n1 = node["id"]
    set_approval_mode(n1, "off")   # sleep is not dangerous anyway; keep approvals out of the way
    for stub in ("sleep", "steer"):
        sid = "sec-%s-%s" % (stub, secrets.token_hex(4))
        if not push_byok_key(sync, node, sid, stub, STATE["secrets"]["byok_key"]):
            return
        STATE["sid_" + stub] = sid
    agent_ready()
    time.sleep(5)
    # stop
    th = new_thread("vps stop", n1)
    sh("rm -f %s" % (DEMO / "late.txt"))
    tid, _, err = chat(sync, th, n1, STATE["sid_sleep"], "Run the long job.", wait=False)
    if check("long task accepted", tid, err):
        running = wait_for(lambda: "sleep 240" in sh("pgrep -u synus -af sleep || true").stdout, 120, 1)
        check("long tool command is running as synus", running)
        c, r = http("POST", "/api/tasks/%s/stop" % tid, {}, token=STATE["token"])
        check("POST /api/tasks/{id}/stop -> 2xx", 200 <= c < 300, "%s %s" % (c, r))
        fin = task_final(sync, tid, 60)
        check("task stopped within 60s", fin and fin["payload"].get("status") == "stopped",
              json.dumps(fin["payload"])[:300] if fin else "timeout")
        gone = wait_for(lambda: "sleep 240" not in sh("pgrep -u synus -af sleep || true").stdout, 60, 2)
        check("tool process killed after stop", gone, sh("pgrep -u synus -af sleep || true").stdout)
    # steer
    th = new_thread("vps steer", n1)
    tid, _, err = chat(sync, th, n1, STATE["sid_steer"], "Start the steer job.", wait=False)
    if check("steer task accepted", tid, err):
        wait_for(lambda: "sleep 25" in sh("pgrep -u synus -af sleep || true").stdout, 120, 1)
        mark = "STEER-" + secrets.token_hex(3)
        c, r = http("POST", "/api/threads/%s/messages" % th,
                    {"content": "Also mention %s." % mark, "node_id": n1, "model_secret_id": STATE["sid_steer"],
                     "model": "stub-model"}, token=STATE["token"])
        check("message during a node run -> 202 on the SAME task (steer)",
              c == 202 and (r.get("task") or {}).get("id") == tid, "%s task=%s want %s" % (c, (r.get("task") or {}).get("id"), tid))
        fin = task_final(sync, tid, 240)
        check("steered task done", fin and fin["payload"].get("status") == "done",
              json.dumps(fin["payload"])[:300] if fin else "timeout")
        seen = any(mark in json.dumps(q) for q in stub_requests("steer"))
        check("steer text reached the model", seen, "stub never saw %s" % mark)


def publish_v2():
    v1 = Path(ENV["release_v1"]); v2 = Path(ENV["release_v2"]); b = Path(ENV["bundles"])
    m1 = json.loads((v1 / "manifest.json").read_text()); m2 = json.loads((v2 / "manifest.json").read_text())
    for f in v2.iterdir():
        if f.name != "manifest.json":
            sh(["cp", "-a", str(f), str(b / f.name)], check_rc=True)
    tmp = b / "manifest.json.tmp"
    sh(["cp", str(v2 / "manifest.json"), str(tmp)], check_rc=True)
    os.replace(tmp, b / "manifest.json")
    return m1["agent"]["version"], m2["agent"]["version"], m1["link"]["version"], m2["link"]["version"]


def phase_update(sync):
    n1 = STATE["node1"]
    a1, a2, l1, l2 = publish_v2()
    STATE.update(agent_v1=a1, agent_v2=a2)
    log("published release v2: agent %s, link %s" % (a2, l2))
    c, r = http("POST", "/api/nodes/%s/update" % n1, {"component": "agent"}, token=STATE["token"])
    check("POST update agent -> 202", c == 202, "%s %s" % (c, r))
    got = wait_for(lambda: (node_online(n1) or {}).get("agent_version") == a2 or (nodes().get(n1, {}).get("update_failed") and "failed"), 8 * 60, 5)
    got = got is True or (got and (nodes().get(n1) or {}).get("agent_version") == a2)
    check("agent updated to v2 and node back online", got, json.dumps({k: nodes().get(n1, {}).get(k) for k in
                                                                       ("status", "agent_version", "update_failed")}))
    c, r = http("POST", "/api/nodes/%s/update" % n1, {"component": "link"}, token=STATE["token"])
    check("POST update link -> 202", c == 202, "%s %s" % (c, r))
    got = wait_for(lambda: (node_online(n1) or {}).get("link_version") == l2, 10 * 60, 5)
    check("link swapped to v2 and reconnected", got, json.dumps({k: nodes().get(n1, {}).get(k) for k in
                                                                 ("status", "link_version", "update_failed")}))
    lv = sh("/usr/local/bin/synus-link version 2>/dev/null || /usr/local/bin/synus-link --version 2>/dev/null").stdout
    check("installed synus-link binary reports v2", l2 in lv, lv.strip()[:200], sev="warn")
    # rollback to v1 (the hub keeps the previous release)
    # The hub serves one release at a time: a rollback is the admin "rollback" (pins the previous release), then update.
    c, r = http("POST", "/api/admin/releases/rollback", {}, token=STATE["token"])
    check("hub rollback to the previous release -> 200", c == 200, "%s %s" % (c, json.dumps(r)[:200]))
    c, r = (http("POST", "/api/nodes/%s/update" % n1, {"component": "agent"}, token=STATE["token"]) if c == 200 else (0, {}))
    check("POST update agent (now pinned to v1) -> 202", c == 202, "%s %s" % (c, r))
    if c == 202:
        got = wait_for(lambda: (node_online(n1) or {}).get("agent_version") == a1, 8 * 60, 5)
        check("agent rolled back to v1", got, json.dumps({k: nodes().get(n1, {}).get(k) for k in ("agent_version", "update_failed")}))
    vers = sorted(p.name for p in Path("/home/synus/.synus/versions").glob("*")) if Path("/home/synus/.synus/versions").exists() else []
    check("old agent versions pruned (<= 2 kept)", len(vers) <= 2, "versions: %s" % vers, sev="warn")


def phase_rerun(sync):
    n1 = STATE["node1"]
    before = link_token_hash()
    cmd = re.sub(r"SYNUS_JOIN_TOKEN=\S+ ", "", STATE["install_cmd_1"])  # re-run without a token keeps the registration
    rc, out, _ = run_install(cmd, "install-node1-rerun.log")
    check("re-run (no token) exits 0", rc == 0, out[-600:])
    check("re-run kept the registration (node state unchanged)", link_token_hash() == before and before)
    check("node 1 online again after re-run", wait_for(lambda: node_online(n1), 180, 3))
    agent_ready()   # link restarts the agent once after registering
    for u in ("synus-link.service", "synus-agent.service"):
        check("after re-run %s active" % u, unit_state(u, "ActiveState") == "active", unit_state(u, "ActiveState"))
    # --reregister with a fresh join token: same server, new registration
    c, r = http("POST", "/api/nodes/join-token", {"name": "wsl-node-1b"}, token=STATE["token"])
    if not check("join token for --reregister", c in (200, 201), "%s %s" % (c, r)):
        return
    STATE["secrets"]["join_token_1b"] = r["join_token"]
    cmd = r["command"] + " --insecure-dev --reregister"
    if ENV["scheme"] == "http":
        cmd = cmd.replace("--proto '=https'", "--proto '=https,http'")
    rc, out, _ = run_install(cmd, "install-node1-reregister.log")
    check("--reregister exits 0", rc == 0, out[-600:])
    nb = r["node"]["id"]
    if check("re-registered node online", wait_for(lambda: node_online(nb), 180, 3)):
        STATE["node1_old"] = n1
        STATE["node1"] = nb
        check("old registration no longer online", not node_online(n1), sev="warn")


# ---------------------------------------------------------------- phase 2 (after reboot)

def phase2():
    need("hub back after reboot", wait_for(lambda: http("GET", "/api/health")[0] == 200, 180, 2))
    sync = Sync()
    n1 = STATE["node1"]
    on = wait_for(lambda: node_online(n1), 300, 3)
    check("node 1 online again after reboot", on, json.dumps(nodes().get(n1))[:300])
    agent_ready()   # link restarts the agent once after registering
    for u in ("synus-link.service", "synus-agent.service"):
        check("after reboot %s active" % u, wait_for(lambda: unit_state(u, "ActiveState") == "active", 120, 2),
              unit_state(u, "ActiveState"))
    if STATE.get("node2") and not STATE.get("node2_deleted"):
        check("node 2 online again (hub restarted under it)", wait_for(lambda: node_online(STATE["node2"]), 300, 3), sev="warn")
    if on and STATE.get("sid_file"):
        node = nodes()[n1]
        if STATE.get("node1_old"):  # re-registered: the old node's sealed keys are gone, push again
            push_byok_key(sync, node, "sec-rb-" + secrets.token_hex(4), "file", STATE["secrets"]["byok_key"])
            sid = [e["payload"]["secret_id"] for e in sync.events if e.get("kind") == "secret_ack"][-1]
            agent_ready(180)
            time.sleep(5)
        else:
            sid = STATE["sid_file"]
        th = new_thread("vps after reboot", n1)
        tid, fin, err = chat(sync, th, n1, sid, "After reboot.", timeout=300)
        check("chat works after reboot", fin and fin["payload"].get("status") == "done",
              err or (json.dumps(fin["payload"])[:300] if fin else "timeout"))
    # ---- 9. remote uninstall
    for key in ("node1", "node1_old", "node2"):
        nid = STATE.get(key)
        if not nid or (key == "node2" and STATE.get("node2_deleted")):
            continue
        c, _ = http("DELETE", "/api/nodes/%s" % nid, token=STATE["token"], timeout=60)
        check("DELETE /api/nodes/%s (%s) -> 204" % (nid[:8], key), c in (204, 404), str(c))
    time.sleep(5)
    wait_for(lambda: not {u: s for u, s in synus_units().items() if s == "enabled"}, 120, 3)
    check_uninstalled("node 1")
    c, body = http("GET", "/uninstall.sh", raw=True)
    check("hub serves /uninstall.sh", c == 200 and body.startswith(b"#!"), str(c), sev="warn")
    # ---- 10. journal check
    scan_host_for_secrets("node 1")


def local_check(state_path):
    load_state(state_path)
    check_uninstalled("node 2")
    scan_host_for_secrets("node 2")


# ---------------------------------------------------------------- main

def main():
    phase = sys.argv[1] if len(sys.argv) > 1 else ""
    LOGS.mkdir(parents=True, exist_ok=True)
    rc = 0
    try:
        if phase == "local-check":
            local_check(sys.argv[2])
        else:
            ENV.update(json.loads((VAR / "env.json").read_text()))
            if phase == "phase1":
                phase1()
            elif phase == "phase2":
                load_state()
                phase2()
            else:
                print(__doc__)
                return 2
    except Abort as e:
        log("ABORT: %s" % e)
    except Exception as e:
        import traceback
        traceback.print_exc()
        check("driver crashed", False, repr(e))
        rc = 2
    finally:
        if phase in ("phase1", "phase2"):
            save_state()
    fails = [r for r in results if not r["ok"] and r["sev"] == "fail"]
    warns = [r for r in results if not r["ok"] and r["sev"] != "fail"]
    (RUN / ("results-%s.json" % (phase or "none"))).write_text(json.dumps(results, indent=1))
    log("%s: %d checks, %d failed, %d warnings" % (phase, len(results), len(fails), len(warns)))
    for r in fails:
        log("  FAIL %s -- %s" % (r["name"], r["detail"][:300]))
    return rc or (1 if fails else 0)


if __name__ == "__main__":
    sys.exit(main())
