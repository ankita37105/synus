#!/usr/bin/env python3
"""Scenario LLM for the Hermes api_server event-stream capture (see ../README.md).

Re-uses tests/e2e/stub_llm.py (its HTTP handler, OpenAI/Anthropic streaming and request log) and only swaps the
decision step: the scenario is a `SCN=<name>` token in the latest user text, so the stub stays stateless.

  SCN=text     plain streamed answer, no tool
  SCN=tool     terminal `echo capture-tool-ok` -> final
  SCN=fail     terminal `ls /definitely/not/here-capture` (non-zero exit) -> final
  SCN=approve  terminal `rm -rf ./capture-scratch` (dangerous -> approval) -> final
  SCN=deny     same command as approve (driver answers deny) -> final
  SCN=clarify  clarify {questions:[{question, choices}]} -> final
  SCN=steer    terminal `sleep 6` (driver steers while it runs) -> final
  SCN=stop     terminal `sleep 60` (driver stops it)
  SCN=cron     plain answer (cron job prompt)
Anything else (aux calls without tools, title generation) -> short plain reply.
"""
import json
import os
import re
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), *[".."] * 6, "tests", "e2e"))
import stub_llm  # noqa: E402

COMMANDS = {
    "tool": "echo capture-tool-ok",
    "fail": "ls /definitely/not/here-capture",
    "approve": "rm -rf ./capture-scratch",
    "deny": "rm -rf ./capture-scratch",
    "steer": "sleep 6",
    "stop": "sleep 60",
}
CLARIFY_ARGS = {"questions": [{"question": "Which colour should the capture button be?",
                               "choices": ["blue", "green"]}]}


def final_text(scn):
    return "Capture %s done. %s" % (scn, stub_llm.FINAL_MARK)


class H(stub_llm.H):
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b"{}"
        path = self.path.split("?")[0]
        style = "anthropic" if path in ("/v1/messages", "/messages") else "openai"
        if path not in ("/v1/messages", "/messages", "/v1/chat/completions", "/chat/completions"):
            return self._json(404, {"error": {"message": "not found"}})
        try:
            body = json.loads(raw)
        except Exception:
            return self._json(400, {"error": {"message": "bad json"}})
        messages = body.get("messages") or []
        tools = body.get("tools") or []
        names = [stub_llm.tool_name_of(t) for t in tools]
        user = stub_llm.last_user_text(messages, style)
        m = re.search(r"SCN=([a-z]+)", user)
        scn = m.group(1) if m else ""
        n_results = len(stub_llm.tool_results(messages, style))
        tool, text = None, stub_llm.PLAIN_TEXT
        if tools and scn:
            if n_results == 0 and scn in COMMANDS and "terminal" in names:
                tool = ("terminal", json.dumps({"command": COMMANDS[scn]}))
            elif n_results == 0 and scn == "clarify" and "clarify" in names:
                tool = ("clarify", json.dumps(CLARIFY_ARGS))
            else:
                text = final_text(scn)
        self._log({"scn": scn, "style": style, "model": body.get("model"), "stream": bool(body.get("stream")),
                   "n_tools": len(tools), "tool_names": names[:80], "last_user": user[:500],
                   "tool_call": tool[0] if tool else None,
                   "tool_results": [(x or "")[:1500] for x in stub_llm.tool_results(messages, style)][-3:]})
        if style == "anthropic":
            return self._reply_anthropic(body, text=None if tool else text, tool=tool)
        self._reply(body, "chatcmpl-capture", text=None if tool else text, tool=tool)


def main():
    import argparse
    from http.server import ThreadingHTTPServer
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--log", required=True)
    ap.add_argument("--model", default="stub-model")
    stub_llm.args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", stub_llm.args.port), H)
    srv.daemon_threads = True
    print("capture-stub listening on 127.0.0.1:%d" % stub_llm.args.port, flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
