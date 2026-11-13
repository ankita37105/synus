# E2E findings (first harness run, 2026-11-11)

First run (2026-11-11): with the F1 workaround 61/61 passed, the plain run failed 13 checks, all from F1.
2026-11-13 (U25): the workaround is gone (`E2E_WORKAROUNDS` removed); the plain run passes and now also drives the v3.3
server scenarios (approvals, stop, steer, files, clarify, cron, admin proxy, privileged, hub key); see README.

| ID | Severity | Component | Finding | Status |
|---|---|---|---|---|
| F1 | high | link + agent | Fresh node can't run a task: agent resolves the *default* provider before the request's `provider` (`gateway/run_turn_prepare.py::_resolve_session_agent_runtime` → `gateway/run.py::_resolve_runtime_agent_kwargs`); overlay renders `model.provider: ""` and link only adds a `providers:` entry. | fixing |
| F2 | medium | link | `vault/names.go::ResolveBaseURL` rejects `http://` loopback for custom providers (README says allowed) → Ollama-style local models impossible; ack error reason hidden from user. | fixing |
| F3 | low (Windows) | agent | `SSL_CERT_FILE` ignored for self-signed endpoints (truststore OS-only); per-provider `ssl_ca_cert` works. | noted |
| F4 | low | link docs | README provider/env names stale (actual `synus-<hex id>`, `SYNUS_KEY_<HEX>`). | fixing |
| F5 | cosmetic | agent | `install_overlay.sh` substitutes `{{PLACEHOLDER}}` mentions inside template comments. | fixing |
| N1 | cosmetic | agent | `synus gateway run` prints "Hermes Gateway Starting..." banner. | fixing |
| N2 | low | hub | Ciphertext bytes remain in SQLite `control.db-wal` until checkpoint after ack. | fixing |
| N3 | low | hub + link | After the agent restarts (new model key, update) the hub answers a chat with `409 no_server_ready` / `agent_down` until the link's next 30 s heartbeat reports the new agent, although the agent is healthy within seconds. The harness waits for `agent_ok`. A link that sends one `resources` frame right after a restart would close the window. | open |
| N4 | low | link | `synus-link` saves attachments under the *link process's* `~/synus/inbox/<task>/` (`os.UserHomeDir`), while the agent's `~` is its own HOME. They are the same only when link and agent share a home; the harness gives link the agent's HOME. | noted |
| N5 | cosmetic | link | The delegation socket (`synus-priv`, `synus-send-file`, `synus-delegate`) did not exist off Linux. U25 added a development-only Windows listener (`delegate/listen_other.go`, no peer check, warns) and `SYNUS_PRIV_SPOOL` (link/internal/link/privileged_wire.go) so the harness can reach the privileged card. | fixed |
