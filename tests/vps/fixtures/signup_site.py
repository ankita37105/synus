"""Tiny local signup site for tests/vps/signup_test.py (stdlib only).

Routes
  GET  /signup          form: email, password (passwordrules + autocomplete=new-password), confirm
  POST /signup          records email + password + confirm, then redirects to /verify-sent
  GET  /verify?code=..  marks the account verified when the code matches the one issued at signup
  GET  /login           form: email, password
  POST /login           sets a session cookie and redirects to /me when verified and the password matches
  GET  /me              "logged in as <email>" with the cookie, else 401

The site keeps every submitted password in memory (a test fixture on 127.0.0.1, never a real site).
"""

from __future__ import annotations

import http.server
import secrets
import threading
import urllib.parse

PASSWORD_RULES = "minlength: 12; required: lower; required: upper; required: digit;"

_PAGE = ("<!doctype html><html><head><meta charset=utf-8><title>{title}</title></head>"
         "<body><h1>{title}</h1>{body}</body></html>")

_SIGNUP_FORM = (
    '<form id="signup" method="post" action="/signup" autocomplete="on">'
    '<label>Email <input type="email" name="email" id="email" autocomplete="email"></label><br>'
    '<label>Password <input type="password" name="password" id="password" autocomplete="new-password" '
    'minlength="12" passwordrules="' + PASSWORD_RULES + '"></label><br>'
    '<label>Confirm password <input type="password" name="confirm" id="confirm" autocomplete="new-password"></label><br>'
    '<button type="submit" id="submit">Create account</button></form>'
)

_LOGIN_FORM = (
    '<form id="login" method="post" action="/login">'
    '<label>Email <input type="email" name="email" id="email" autocomplete="username"></label><br>'
    '<label>Password <input type="password" name="password" id="password" autocomplete="current-password"></label><br>'
    '<button type="submit" id="submit">Sign in</button></form>'
)


def rules_ok(password: str) -> bool:
    """True when ``password`` satisfies PASSWORD_RULES."""
    return (len(password) >= 12 and any(c.islower() for c in password)
            and any(c.isupper() for c in password) and any(c.isdigit() for c in password))


class SignupSite:
    """Start with ``SignupSite().start()``; ``.origin`` is ``http://127.0.0.1:<port>``."""

    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.accounts: dict[str, dict] = {}   # email -> {password, verified, code}
        self.submissions: list[dict] = []      # every POST /signup: {email, password, confirm}
        self.sessions: dict[str, str] = {}     # cookie -> email
        self.httpd: http.server.ThreadingHTTPServer | None = None
        self.port = 0

    @property
    def origin(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def start(self) -> "SignupSite":
        site = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):  # quiet
                pass

            def _send(self, status: int, title: str, body: str, headers: dict | None = None) -> None:
                data = _PAGE.format(title=title, body=body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(data)))
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(data)

            def _redirect(self, where: str, headers: dict | None = None) -> None:
                self.send_response(303)
                self.send_header("Location", where)
                self.send_header("Content-Length", "0")
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()

            def _form(self) -> dict:
                n = int(self.headers.get("Content-Length") or 0)
                parsed = urllib.parse.parse_qs(self.rfile.read(n).decode(), keep_blank_values=True)
                return {k: v[0] for k, v in parsed.items()}

            def do_GET(self):
                u = urllib.parse.urlsplit(self.path)
                q = urllib.parse.parse_qs(u.query)
                if u.path == "/signup":
                    self._send(200, "Sign up", _SIGNUP_FORM)
                elif u.path == "/verify-sent":
                    self._send(200, "Check your email", "<p>We sent a code.</p>")
                elif u.path == "/verify":
                    code = (q.get("code") or [""])[0]
                    with site.lock:
                        hit = next((a for a in site.accounts.values() if a["code"] == code), None)
                        if hit:
                            hit["verified"] = True
                    self._send(200 if hit else 400, "Verified" if hit else "Bad code", "")
                elif u.path == "/login":
                    self._send(200, "Sign in", _LOGIN_FORM)
                elif u.path == "/me":
                    jar = urllib.parse.parse_qs((self.headers.get("Cookie") or "").replace("; ", "&"))
                    with site.lock:
                        email = site.sessions.get(jar.get("sid", [""])[0])
                    if email:
                        self._send(200, "Account", f"<p id=who>logged in as {email}</p>")
                    else:
                        self._send(401, "Not signed in", "")
                else:
                    self._send(404, "Not found", "")

            def do_POST(self):
                u = urllib.parse.urlsplit(self.path)
                f = self._form()
                if u.path == "/signup":
                    email, pw, confirm = f.get("email", ""), f.get("password", ""), f.get("confirm", "")
                    with site.lock:
                        site.submissions.append({"email": email, "password": pw, "confirm": confirm})
                        ok = bool(email and pw and pw == confirm and rules_ok(pw))
                        if ok:
                            # a repeated signup (the "replaces" retry) overwrites the password, new code
                            site.accounts[email] = {"password": pw, "verified": False, "code": secrets.token_hex(6)}
                    if ok:
                        self._redirect("/verify-sent")
                    else:
                        self._send(400, "Sign up", "<p id=err>rejected</p>" + _SIGNUP_FORM)
                elif u.path == "/login":
                    email, pw = f.get("email", ""), f.get("password", "")
                    sid = ""
                    with site.lock:
                        acc = site.accounts.get(email)
                        good = bool(acc and acc["verified"] and acc["password"] == pw)
                        if good:
                            sid = secrets.token_hex(16)
                            site.sessions[sid] = email
                    if good:
                        self._redirect("/me", {"Set-Cookie": f"sid={sid}; Path=/; HttpOnly"})
                    else:
                        self._send(401, "Sign in", "<p id=err>invalid login</p>" + _LOGIN_FORM)
                else:
                    self._send(404, "Not found", "")

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.httpd.server_address[1]
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        return self

    def code_for(self, email: str) -> str:
        with self.lock:
            return self.accounts[email]["code"]

    def stop(self) -> None:
        if self.httpd:
            self.httpd.shutdown()
            self.httpd.server_close()


if __name__ == "__main__":  # manual run: python signup_site.py
    s = SignupSite().start()
    print(s.origin + "/signup")
    threading.Event().wait()
