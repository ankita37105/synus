#!/usr/bin/env python3
"""Deterministic OpenAI-compatible stub LLM for the Synus e2e harness (stdlib only).

Endpoints
  GET  /v1/models
  POST /v1/chat/completions   (stream=true -> SSE, otherwise one JSON body)

Script (decided per request, so it is stateless and survives agent restarts):
  * request offers tools and the transcript has no tool result after the last
    user message -> reply with ONE `terminal` tool call (--tool-command)
  * transcript already holds a tool result -> final answer containing FINAL_MARK
  * no tools offered (aux calls such as title generation) -> short plain reply

Every request is appended as a JSON line to --log (headers that matter, model,
system prompt, last user text, whether it chose a tool call) so the driver can
assert what the agent actually sent.
"""
import argparse
import json
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

FINAL_MARK = "STUB-FINAL-OK"
FINAL_TEXT = ("All done. I created hello.txt in the demo project folder. "
              "Nothing else needed. " + FINAL_MARK)
PLAIN_TEXT = "Stub reply. " + FINAL_MARK

args = None
log_lock = threading.Lock()


def text_of(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(p.get("text", "") for p in content if isinstance(p, dict))
    return ""


def decide(messages, tools):
    last_user = max((i for i, m in enumerate(messages) if m.get("role") == "user"), default=-1)
    tool_seen = any(m.get("role") == "tool" for m in messages[last_user + 1:])
    if tool_seen:
        return "final"
    if tools:
        return "tool"
    return "plain"


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *a):  # quiet
        sys.stderr.write("stub-llm: " + fmt % a + "\n")

    def _json(self, code, obj):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        if self.path.split("?")[0] in ("/v1/models", "/models"):
            self._json(200, {"object": "list", "data": [
                {"id": args.model, "object": "model", "created": 0, "owned_by": "stub"}]})
        elif self.path == "/health":
            self._json(200, {"ok": True})
        else:
            self._json(404, {"error": {"message": "not found", "type": "invalid_request_error"}})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b"{}"
        if self.path.split("?")[0] not in ("/v1/chat/completions", "/chat/completions"):
            return self._json(404, {"error": {"message": "not found"}})
        try:
            body = json.loads(raw)
        except Exception:
            return self._json(400, {"error": {"message": "bad json"}})
        messages = body.get("messages") or []
        tools = body.get("tools") or []
        mode = decide(messages, tools)
        system = "\n".join(text_of(m.get("content")) for m in messages if m.get("role") in ("system", "developer"))
        users = [text_of(m.get("content")) for m in messages if m.get("role") == "user"]
        rec = {
            "ts": time.time(), "mode": mode, "model": body.get("model"), "stream": bool(body.get("stream")),
            "authorization": self.headers.get("Authorization", ""), "n_tools": len(tools),
            "system": system[:20000], "last_user": (users[-1] if users else "")[:2000],
            "tool_names": [t.get("function", {}).get("name") for t in tools][:80],
        }
        with log_lock, open(args.log, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec) + "\n")

        cid = "chatcmpl-stub-%d" % int(time.time() * 1000)
        tool_names = rec["tool_names"]
        tname = "terminal" if "terminal" in tool_names else (tool_names[0] if tool_names else "terminal")
        if mode == "tool":
            targs = {"command": args.tool_command}
            self._reply(body, cid, text=None, tool=(tname, json.dumps(targs)))
        else:
            self._reply(body, cid, text=FINAL_TEXT if mode == "final" else PLAIN_TEXT, tool=None)

    def _reply(self, body, cid, text, tool):
        model = body.get("model") or args.model
        usage = {"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}
        if not body.get("stream"):
            msg = {"role": "assistant", "content": text}
            fin = "stop"
            if tool:
                msg = {"role": "assistant", "content": None, "tool_calls": [
                    {"id": "call_stub_1", "type": "function", "function": {"name": tool[0], "arguments": tool[1]}}]}
                fin = "tool_calls"
            return self._json(200, {"id": cid, "object": "chat.completion", "created": int(time.time()),
                                    "model": model, "choices": [{"index": 0, "message": msg, "finish_reason": fin}],
                                    "usage": usage})
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

        def send(delta, finish=None, extra=None):
            chunk = {"id": cid, "object": "chat.completion.chunk", "created": int(time.time()), "model": model,
                     "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            if extra:
                chunk.update(extra)
            data = ("data: " + json.dumps(chunk) + "\n\n").encode()
            self.wfile.write(b"%x\r\n" % len(data) + data + b"\r\n")
            self.wfile.flush()

        send({"role": "assistant", "content": ""})
        if tool:
            time.sleep(0.05)
            send({"tool_calls": [{"index": 0, "id": "call_stub_1", "type": "function",
                                  "function": {"name": tool[0], "arguments": ""}}]})
            a = tool[1]
            for i in range(0, len(a), 16):
                send({"tool_calls": [{"index": 0, "function": {"arguments": a[i:i + 16]}}]})
            send({}, finish="tool_calls")
        else:
            words = text.split(" ")
            for i, w in enumerate(words):
                send({"content": w + (" " if i < len(words) - 1 else "")})
                time.sleep(0.03)  # visibly separate deltas
            send({}, finish="stop")
        send({}, extra={"usage": usage, "choices": []})
        end = b"data: [DONE]\n\n"
        self.wfile.write(b"%x\r\n" % len(end) + end + b"\r\n0\r\n\r\n")
        self.wfile.flush()
        self.close_connection = True


def main():
    global args
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--log", required=True)
    ap.add_argument("--model", default="stub-model")
    ap.add_argument("--tool-command", required=True)
    ap.add_argument("--tls-cert", help="PEM cert to serve https (synus-link only accepts https base_urls)")
    ap.add_argument("--tls-key")
    args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), H)
    srv.daemon_threads = True
    if args.tls_cert:
        import ssl
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(args.tls_cert, args.tls_key)
        srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    print("stub-llm listening on 127.0.0.1:%d (tls=%s)" % (args.port, bool(args.tls_cert)), flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
