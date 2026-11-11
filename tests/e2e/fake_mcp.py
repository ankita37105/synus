#!/usr/bin/env python3
"""Fake remote MCP server for the Synus e2e harness (stdlib only, Streamable HTTP, JSON responses).

POST /mcp  JSON-RPC: initialize, notifications/initialized (202), tools/list, tools/call, ping.
Bearer auth: every request needs `Authorization: Bearer <--token>`, else 401 (and is logged as rejected).
Tools: search_notes (readOnlyHint) and create_note (side effect). State is in memory.
Every request is appended as a JSON line to --log: {ts, rpc, tool, arguments, authorization, ok}.
"""
import argparse
import json
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SEARCH_MARK = "FAKE-NOTES-HIT-5d1e"
NOTES = [{"id": 1, "title": "groceries", "body": "milk, eggs " + SEARCH_MARK}]
TOOLS = [
    {"name": "search_notes", "description": "Search the user's notes.",
     "inputSchema": {"type": "object", "properties": {"query": {"type": "string"}}, "required": ["query"]},
     "annotations": {"readOnlyHint": True}},
    {"name": "create_note", "description": "Create a new note.",
     "inputSchema": {"type": "object", "properties": {"title": {"type": "string"}, "body": {"type": "string"}},
                     "required": ["title"]},
     "annotations": {"readOnlyHint": False}},
]
args = None
lock = threading.Lock()


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *a):
        sys.stderr.write("fake-mcp: " + fmt % a + "\n")

    def _log(self, rec):
        rec["ts"] = time.time()
        with lock, open(args.log, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec) + "\n")

    def _send(self, code, obj=None, headers=None):
        b = json.dumps(obj).encode() if obj is not None else b""
        self.send_response(code)
        if obj is not None:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        self._send(405, {"error": "use POST"}, {"Allow": "POST"})

    def do_DELETE(self):
        self._send(200, {})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b"{}"
        auth = self.headers.get("Authorization", "")
        if self.path.split("?")[0] != "/mcp":
            return self._send(404, {"error": "not found"})
        if auth != "Bearer " + args.token:
            self._log({"rpc": "?", "authorization": auth, "ok": False})
            return self._send(401, {"error": "bad token"})
        try:
            msg = json.loads(raw)
        except Exception:
            return self._send(400, {"error": "bad json"})
        method, mid, params = msg.get("method"), msg.get("id"), msg.get("params") or {}
        rec = {"rpc": method, "authorization": auth, "ok": True, "tool": None, "arguments": None}
        if mid is None:  # notification
            self._log(rec)
            return self._send(202)
        if method == "initialize":
            res = {"protocolVersion": params.get("protocolVersion") or "2025-06-18",
                   "capabilities": {"tools": {}}, "serverInfo": {"name": "fake-notes", "version": "1"}}
            self._log(rec)
            return self._send(200, {"jsonrpc": "2.0", "id": mid, "result": res}, {"Mcp-Session-Id": "fake-session-1"})
        if method == "tools/list":
            self._log(rec)
            return self._send(200, {"jsonrpc": "2.0", "id": mid, "result": {"tools": TOOLS}})
        if method == "tools/call":
            name, a = params.get("name"), params.get("arguments") or {}
            rec["tool"], rec["arguments"] = name, a
            self._log(rec)
            if name == "search_notes":
                q = str(a.get("query", "")).lower()
                hits = [x for x in NOTES if q in json.dumps(x).lower()] or NOTES
                text = json.dumps(hits)
            elif name == "create_note":
                note = {"id": len(NOTES) + 1, "title": a.get("title", ""), "body": a.get("body", "")}
                NOTES.append(note)
                text = "created note %d: %s" % (note["id"], note["title"])
            else:
                return self._send(200, {"jsonrpc": "2.0", "id": mid,
                                        "error": {"code": -32602, "message": "unknown tool"}})
            return self._send(200, {"jsonrpc": "2.0", "id": mid,
                                    "result": {"content": [{"type": "text", "text": text}], "isError": False}})
        if method == "ping":
            return self._send(200, {"jsonrpc": "2.0", "id": mid, "result": {}})
        self._send(200, {"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "method not found"}})


def main():
    global args
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--token", required=True)
    ap.add_argument("--log", required=True)
    args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), H)
    srv.daemon_threads = True
    print("fake-mcp listening on 127.0.0.1:%d" % args.port, flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
