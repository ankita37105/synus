# E2E findings (first harness run, 2026-11-11)

`E2E_WORKAROUNDS=default-provider bash tests/e2e/run.sh` → 61/61 checks pass. Plain run fails 13 checks, all from F1.

| ID | Severity | Component | Finding | Status |
|---|---|---|---|---|
| F1 | high | link + agent | Fresh node can't run a task: agent resolves the *default* provider before the request's `provider` (`gateway/run_turn_prepare.py::_resolve_session_agent_runtime` → `gateway/run.py::_resolve_runtime_agent_kwargs`); overlay renders `model.provider: ""` and link only adds a `providers:` entry. | fixing |
| F2 | medium | link | `vault/names.go::ResolveBaseURL` rejects `http://` loopback for custom providers (README says allowed) → Ollama-style local models impossible; ack error reason hidden from user. | fixing |
| F3 | low (Windows) | agent | `SSL_CERT_FILE` ignored for self-signed endpoints (truststore OS-only); per-provider `ssl_ca_cert` works. | noted |
| F4 | low | link docs | README provider/env names stale (actual `synus-<hex id>`, `SYNUS_KEY_<HEX>`). | fixing |
| F5 | cosmetic | agent | `install_overlay.sh` substitutes `{{PLACEHOLDER}}` mentions inside template comments. | fixing |
| N1 | cosmetic | agent | `synus gateway run` prints "Hermes Gateway Starting..." banner. | fixing |
| N2 | low | hub | Ciphertext bytes remain in SQLite `control.db-wal` until checkpoint after ack. | fixing |
