#!/usr/bin/env python3
"""Capture the REAL Hermes api_server event stream into fixtures (see ../README.md).

Starts capture_stub.py (the e2e stub LLM with scenario decisions) and a real `synus gateway run` with a throwaway
SYNUS_HOME whose API server listens on loopback, then drives /v1/runs scenarios and the admin/cron endpoints,
saving raw SSE bytes (<name>.sse) and the request/response log plus parsed events (<name>.json) into ../.

  <dev>\\.venvs\\synus-agent\\Scripts\\python link/internal/link/testdata/hermes/capture/capture.py
"""
import json
import os
import queue
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
OUT = HERE.parent
REPO = HERE.parents[5]
AGENT = REPO / "agent"
VENV = Path(os.environ.get("SYNUS_AGENT_VENV", r"<dev>\.venvs\synus-agent"))
PY = VENV / ("Scripts/python.exe" if os.name == "nt" else "bin/python")
KEY = "capture-" + "k" * 40  # throwaway loopback key (startup guard wants >=16 chars)
SESSION_KEY = "thread_capture_0001"
RUN_TIMEOUT = int(os.environ.get("CAPTURE_RUN_TIMEOUT", "600"))
ONLY = set(filter(None, os.environ.get("CAPTURE_ONLY", "").split(",")))


# toolsets.py excludes `clarify` from the api_server posture ("hermes-api-server"), so the clarify scenarios opt in.
CLARIFY_TOOLSETS = """platform_toolsets:
  api_server: [hermes-api-server, clarify]
"""


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


STUB_PORT, API_PORT = free_port(), free_port()
BASE = "http://127.0.0.1:%d" % API_PORT
TMP = Path(tempfile.mkdtemp(prefix="hermes-capture-"))
HOME = TMP / "synus-home"
WORK = TMP / "work"
USERHOME = TMP / "userhome"
procs = []


def log(*a):
    print("[capture]", *a, flush=True)


def write_home():
    for d in (HOME, WORK, USERHOME, WORK / "capture-scratch"):
        d.mkdir(parents=True, exist_ok=True)
    (WORK / "capture-scratch" / "keep.txt").write_text("x")
    fwd = lambda p: str(p).replace("\\", "/")  # noqa: E731
    (HOME / "config.yaml").write_text("""model:
  default: stub-model
  provider: custom
  base_url: http://127.0.0.1:%d/v1
  api_key: stub-key
  streaming: true
  context_length: 128000
terminal:
  backend: local
  cwd: "%s"
  timeout: 120
approvals:
  mode: manual
  timeout: 120
memory:
  memory_enabled: true
  user_profile_enabled: true
agent:
  max_turns: 20
%s""" % (STUB_PORT, fwd(WORK), CLARIFY_TOOLSETS if os.environ.get("CAPTURE_CLARIFY") == "1" else ""), encoding="utf-8")
    (HOME / ".env").write_text("API_SERVER_ENABLED=true\nAPI_SERVER_HOST=127.0.0.1\nAPI_SERVER_PORT=%d\n"
                               "API_SERVER_KEY=%s\n" % (API_PORT, KEY), encoding="utf-8")


def env():
    e = {k: v for k, v in os.environ.items()
         if k.upper() not in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "HERMES_HOME", "OPENAI_API_KEY",
                              "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY")}
    e.update({"SYNUS_HOME": str(HOME), "HOME": str(USERHOME), "USERPROFILE": str(USERHOME), "PYTHONUTF8": "1",
              "NO_PROXY": "127.0.0.1,localhost",
              "PYTHONPATH": os.pathsep.join(filter(None, [str(AGENT), e.get("PYTHONPATH", "")]))})
    return e


def spawn(name, argv, **kw):
    fh = open(TMP / ("%s.log" % name), "wb")
    p = subprocess.Popen(argv, stdout=fh, stderr=subprocess.STDOUT, **kw)
    procs.append(p)
    return p


def http(method, path, body=None, headers=None, timeout=30):
    h = {"Authorization": "Bearer " + KEY}
    if body is not None:
        h["Content-Type"] = "application/json"
    h.update(headers or {})
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=h)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            raw, code, rh = r.read(), r.status, dict(r.headers)
    except urllib.error.HTTPError as e:
        raw, code, rh = e.read(), e.code, dict(e.headers)
    try:
        parsed = json.loads(raw)
    except Exception:
        parsed = raw.decode("utf-8", "replace")
    shown = {k: ("Bearer <API_SERVER_KEY>" if k == "Authorization" else v) for k, v in h.items()}
    return {"method": method, "path": path, "request_headers": shown, "request_body": body, "status": code,
            "response_headers": {k: v for k, v in rh.items() if k.lower().startswith(("x-hermes", "content-type",
                                                                                       "idempotent", "location"))},
            "response": parsed}


class Stream(threading.Thread):
    """GET /v1/runs/{id}/events: raw bytes to a buffer, parsed frames to a queue."""

    def __init__(self, run_id, last_seq=None):
        super().__init__(daemon=True)
        self.run_id, self.last_seq = run_id, last_seq
        self.raw = bytearray()
        self.events = []
        self.q = queue.Queue()
        self.done = threading.Event()
        self.headers = {}

    def run(self):
        h = {"Authorization": "Bearer " + KEY, "Accept": "text/event-stream"}
        if self.last_seq is not None:
            h["Last-Event-ID"] = str(self.last_seq)
        req = urllib.request.Request(BASE + "/v1/runs/%s/events" % self.run_id, headers=h)
        try:
            with urllib.request.urlopen(req, timeout=RUN_TIMEOUT) as r:
                self.headers = dict(r.headers)
                buf = b""
                while True:
                    chunk = r.read1(65536) if hasattr(r, "read1") else r.read(1)
                    if not chunk:
                        break
                    self.raw += chunk
                    buf += chunk
                    while b"\n\n" in buf:
                        frame, buf = buf.split(b"\n\n", 1)
                        data = [ln[5:].lstrip() for ln in frame.split(b"\n") if ln.startswith(b"data:")]
                        if data:
                            try:
                                ev = json.loads(b"\n".join(data))
                            except Exception:
                                ev = {"_unparsed": b"\n".join(data).decode("utf-8", "replace")}
                            self.events.append(ev)
                            self.q.put(ev)
                        if b": stream closed" in frame:
                            self.done.set()
        except Exception as e:  # noqa: BLE001
            self.raw += ("\n# capture: stream error %r\n" % e).encode()
        self.done.set()
        self.q.put(None)

    def wait_for(self, pred, timeout=RUN_TIMEOUT):
        end = time.time() + timeout
        while time.time() < end:
            try:
                ev = self.q.get(timeout=max(0.1, end - time.time()))
            except queue.Empty:
                break
            if ev is None:
                return None
            if pred(ev):
                return ev
        return None


def start_run(text, extra_body=None, headers=None, key=None):
    body = {"input": text}
    body.update(extra_body or {})
    h = {"X-Hermes-Session-Key": key or SESSION_KEY}
    h.update(headers or {})
    return http("POST", "/v1/runs", body, headers=h)


def save(name, sse=None, record=None):
    if sse is not None:
        (OUT / (name + ".sse")).write_bytes(bytes(sse.raw))
    if record is not None:
        (OUT / (name + ".json")).write_text(json.dumps(record, indent=2, ensure_ascii=False, default=str) + "\n",
                                            encoding="utf-8")
    log("saved", name)


def is_terminal(ev):
    return str(ev.get("event", "")).startswith("run.") and ev.get("event") in (
        "run.completed", "run.failed", "run.cancelled", "run.stopped", "run.interrupted")


def scenario(name, text, react=None, idem=None, key=None, save_as=None):
    if ONLY and name not in ONLY:
        return
    log("scenario", name)
    hdr = {"Idempotency-Key": idem} if idem else {}
    started = start_run(text, headers=hdr, key=key)
    calls = [started]
    rec = {"scenario": name, "calls": calls}
    run_id = (started.get("response") or {}).get("run_id") if isinstance(started.get("response"), dict) else None
    if not run_id:
        save(name, record=rec)
        return
    st = Stream(run_id)
    st.start()
    if react:
        react(st, run_id, calls)
    st.done.wait(RUN_TIMEOUT)
    calls.append(http("GET", "/v1/runs/%s" % run_id))
    rec.update({"run_id": run_id, "sse_response_headers": st.headers, "events": st.events})
    save(save_as or name, st, rec)
    return run_id, st


def ctl_body(ev, field, value):
    """Approval/clarify response body: under session authority the server wants exactly these three keys."""
    rid = ev.get("request_id") or ev.get("prompt_id") or ev.get("approval_id") or ev.get("clarify_id")
    return {"request_id": rid, "execution_generation": ev.get("execution_generation"), field: value}


def react_approval(choice):
    def f(st, run_id, calls):
        ev = st.wait_for(lambda e: e.get("event") == "approval.request")
        if not ev:
            return
        time.sleep(0.3)
        calls.append(http("POST", "/v1/runs/%s/approval" % run_id, ctl_body(ev, "choice", choice)))
    return f


def react_clarify(st, run_id, calls):
    ev = st.wait_for(lambda e: e.get("event") == "clarify.request")
    if not ev:
        return
    time.sleep(0.3)
    calls.append(http("POST", "/v1/runs/%s/clarify" % run_id, ctl_body(ev, "answer", "green")))


def react_steer(st, run_id, calls):
    if st.wait_for(lambda e: e.get("event") == "tool.started"):
        time.sleep(1.0)
        calls.append(http("POST", "/v1/runs/%s/steer" % run_id, {"input": "Also mention the word STEERED."}))


def react_stop(st, run_id, calls):
    if st.wait_for(lambda e: e.get("event") == "tool.started"):
        time.sleep(1.5)
        calls.append(http("POST", "/v1/runs/%s/stop" % run_id, {}))


def session_stream(name, text):
    """POST /api/sessions + /api/sessions/{id}/chat/stream: the OTHER SSE surface (it is the only one that
    emits tool.failed / tool.progress / assistant.*), recorded raw for comparison with /v1/runs."""
    if ONLY and name not in ONLY:
        return
    log("scenario", name)
    calls = [http("POST", "/api/sessions", {"id": "capture_session_" + name})]
    sid = "capture_session_" + name
    req = urllib.request.Request(BASE + "/api/sessions/%s/chat/stream" % sid, method="POST",
                                 data=json.dumps({"message": text}).encode(),
                                 headers={"Authorization": "Bearer " + KEY, "Content-Type": "application/json",
                                          "Accept": "text/event-stream"})
    raw, events = bytearray(), []
    try:
        with urllib.request.urlopen(req, timeout=RUN_TIMEOUT) as r:
            hdrs = dict(r.headers)
            while True:
                chunk = r.read1(65536)
                if not chunk:
                    break
                raw += chunk
    except Exception as e:  # noqa: BLE001
        hdrs = {}
        raw += ("\n# capture: stream error %r\n" % e).encode()
    for frame in bytes(raw).split(b"\n\n"):
        ev = {}
        for ln in frame.split(b"\n"):
            if ln.startswith(b"event:"):
                ev["_sse_event"] = ln[6:].strip().decode()
            elif ln.startswith(b"data:"):
                try:
                    ev["data"] = json.loads(ln[5:].strip())
                except Exception:
                    ev["data"] = ln[5:].strip().decode("utf-8", "replace")
        if ev:
            events.append(ev)

    class _S:
        pass
    s = _S()
    s.raw = raw
    save(name, s, {"scenario": name, "calls": calls, "sse_request": {"path": "/api/sessions/%s/chat/stream" % sid,
                                                                     "body": {"message": text}},
                   "sse_response_headers": hdrs, "events": events})


def followup():
    """Two /v1/runs under one X-Hermes-Session-Key: the second turn continues the first one's transcript."""
    if ONLY and "run_session_followup" not in ONLY:
        return
    key = "thread_followup_0002"
    a = scenario("run_session_followup", "SCN=text First turn.", key=key, save_as="run_session_followup_1")
    b = scenario("run_session_followup", "SCN=text Second turn.", key=key, save_as="run_session_followup_2")
    calls = [http("GET", "/api/sessions")]
    sid = None
    for r in (a, b):
        if r:
            calls.append(http("GET", "/v1/runs/%s" % r[0]))
    for c in calls[1:]:
        if isinstance(c.get("response"), dict) and c["response"].get("session_id"):
            sid = c["response"]["session_id"]
    if sid:
        calls.append(http("GET", "/api/sessions/%s/messages" % sid))
    save("run_session_followup", record={"scenario": "run_session_followup", "session_key": key, "session_id": sid,
                                         "run_ids": [r[0] for r in (a, b) if r], "calls": calls})


def admin():
    if ONLY and "admin" not in ONLY:
        return
    calls = []
    for p in ("/health", "/health/detailed", "/v1/health", "/v1/models", "/v1/capabilities", "/api/model/options",
              "/v1/skills", "/v1/toolsets", "/api/sessions"):
        calls.append(http("GET", p))
    sessions = calls[-1].get("response")
    sid = None
    if isinstance(sessions, dict):
        lst = sessions.get("sessions") or sessions.get("data") or []
        sid = lst[0].get("id") if lst and isinstance(lst[0], dict) else None
    if sid:
        calls.append(http("GET", "/api/sessions/%s" % sid))
        calls.append(http("GET", "/api/sessions/%s/messages" % sid))
    # endpoints the build plan assumes; recorded to document what the server answers
    for p in ("/api/memory", "/v1/memory", "/api/doctor", "/api/skills", "/api/toolsets", "/api/config",
              "/api/platforms"):
        calls.append(http("GET", p))
    save("admin_endpoints", record={"scenario": "admin", "calls": calls})


def cron():
    if ONLY and "cron" not in ONLY:
        return
    calls = [http("GET", "/api/jobs")]
    created = http("POST", "/api/jobs", {"name": "capture-job", "schedule": "every 1h",
                                         "prompt": "SCN=cron say hi", "deliver": "local"})
    calls.append(created)
    job = (created.get("response") or {}).get("job") if isinstance(created.get("response"), dict) else None
    jid = job.get("id") if isinstance(job, dict) else None
    if jid:
        calls.append(http("GET", "/api/jobs/%s" % jid))
        calls.append(http("PATCH", "/api/jobs/%s" % jid, {"schedule": "every 2h"}))
        calls.append(http("POST", "/api/jobs/%s/pause" % jid, {}))
        calls.append(http("POST", "/api/jobs/%s/resume" % jid, {}))
        calls.append(http("POST", "/api/jobs/%s/run" % jid, {}))
        time.sleep(int(os.environ.get("CAPTURE_CRON_WAIT", "90")))  # /run only marks the job due; the 60s scheduler tick runs it
        calls.append(http("GET", "/api/jobs/%s" % jid))
        calls.append(http("GET", "/api/jobs"))
        calls.append(http("DELETE", "/api/jobs/%s" % jid))
    save("cron_jobs", record={"scenario": "cron", "calls": calls})


def main():
    write_home()
    stub_log = TMP / "stub-requests.jsonl"
    spawn("stub", [str(PY), "-I", str(HERE / "capture_stub.py"), "--port", str(STUB_PORT), "--log", str(stub_log)])
    exe = VENV / ("Scripts/synus.exe" if os.name == "nt" else "bin/synus")
    spawn("agent", [str(exe), "gateway", "run"], env=env(), cwd=str(WORK))
    end = time.time() + 2 * RUN_TIMEOUT
    while time.time() < end:
        try:
            if http("GET", "/health", timeout=3)["status"] == 200:
                break
        except Exception:
            pass
        time.sleep(1)
    else:
        log("agent never became healthy; logs in", TMP)
        return 1
    log("agent healthy on", BASE, "tmp", TMP)
    agent_log = HOME / "logs" / "agent.log"
    end = time.time() + RUN_TIMEOUT
    while time.time() < end:  # the first turn otherwise waits behind the (slow on a busy PC) warm-up
        if agent_log.exists() and "Turn machinery warmed" in agent_log.read_text("utf-8", "replace"):
            break
        time.sleep(2)
    log("turn machinery warm")
    r = scenario("run_text", "SCN=text Say hello.", idem="capture-text-1")
    if r and (not ONLY or "run_text_replay" in ONLY or "run_text" in ONLY):
        # same Idempotency-Key + body again: replay of the accepted run; then a reattach from seq 2
        rec = {"scenario": "run_text_replay", "calls": [
            start_run("SCN=text Say hello.", headers={"Idempotency-Key": "capture-text-1"}),
            start_run("SCN=text a different body", headers={"Idempotency-Key": "capture-text-1"})]}
        st = Stream(r[0], last_seq=2)
        st.start()
        st.done.wait(20)
        rec["reattach_last_event_id"] = 2
        rec["events"] = st.events
        save("run_text_reattach", st, rec)
    scenario("run_tool", "SCN=tool Run a command.")
    scenario("run_tool_failed", "SCN=fail List a missing dir.")
    scenario("run_approval_approve", "SCN=approve Clean the scratch dir.", react_approval("once"))
    scenario("run_approval_deny", "SCN=deny Clean the scratch dir.", react_approval("deny"))
    scenario("run_clarify", "SCN=clarify Pick a colour.", react_clarify)  # needs CAPTURE_CLARIFY=1 to be offered
    followup()
    scenario("run_steer", "SCN=steer Wait a bit.", react_steer)
    scenario("run_stop", "SCN=stop Wait a long time.", react_stop)
    session_stream("session_stream_tool_failed", "SCN=fail List a missing dir.")
    admin()
    cron()
    if stub_log.exists():
        shutil.copy(stub_log, OUT / ("capture-stub-requests%s.jsonl" % ("-" + "+".join(sorted(ONLY)) if ONLY else "")))
    log("done; agent log at", TMP / "agent.log")
    return 0


if __name__ == "__main__":
    try:
        rc = main()
    finally:
        for p in procs:
            try:
                p.terminate()
                p.wait(10)
            except Exception:
                p.kill()
    sys.exit(rc)
