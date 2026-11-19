# Synus changes to upstream files

Base: Hermes Agent v0.23.1 (MIT, Nous Research). Every edit below is marked `SYNUS:` in the file.
New Synus-only files (no merge risk): `synus_brand.py`, `NOTICE`, `SYNUS_VERSION`, `SYNUS_CHANGES.md`,
`UPDATING.md`, `overlay/`, `scripts/synus/`, `tests/synus/`, `.github/workflows/synus-*.yml`.
`LICENSE` is untouched (a test asserts it).

The brand is ON by default; `SYNUS_BRAND=0` restores upstream strings and defaults (used to run the
upstream test suite).

## Edited upstream files

| File | Why |
|---|---|
| `pyproject.toml` | add `synus` console script next to `hermes` |
| `hermes_bootstrap.py` | seed `HERMES_HOME` from `SYNUS_HOME` / `~/.synus` before any entry point reads it |
| `hermes_constants.py` | same seeding; brand default home (`~/.synus`, `%LOCALAPPDATA%\synus`); treat `.synus` like `.hermes` in home/profile-root detection; sudo-invoker home |
| `agent/prompt_builder.py` | fallback identity `DEFAULT_AGENT_IDENTITY` and help-guidance text rebranded (upstream text untouched, overridden after definition); load `<home>/SYNUS.md` as global context (deduped against an identical project context); `_find_hermes_md` also accepts `SYNUS.md` / `.synus.md` in the working dir (brand on only, after `.hermes.md`/`HERMES.md`) |
| `tools/file_tools_write_guards.py` | `synus.md` / `.synus.md` join the protected agent-instruction basenames (they are now loaded as project context) |
| `agent/system_prompt.py` | single choke point: `rebrand_text()` over the assembled stable/context/volatile prompt tiers |
| `hermes_cli/default_soul.py` | seeded default `SOUL.md` text rebranded |
| `hermes_cli/skin_engine.py` | Hermes-branded built-in skins (default/mono/daylight) get Synus name, welcome text, logo |
| `hermes_cli/banner.py` | banner title/version label, "Nous Research" tag, no link to the upstream release page |
| `hermes_cli/_parser.py` | `prog`, description, epilog; every `--help` screen passes through `synus_brand.help_text()` |
| `hermes_cli/subcommands/update.py` | help string |
| `hermes_cli/main.py` | `synus update` refuses (upstream self-update off), `synus dashboard`/`serve` refuse unless `SYNUS_ALLOW_DASHBOARD=1` |
| `hermes_cli/config_defaults.py` | `synus_brand.apply_config_defaults(DEFAULT_CONFIG)`: `updates.check=false`, `model_catalog.enabled=false`, plugin update polling off, telemetry off |
| `hermes_cli/version_info.py` | outbound `User-Agent` product token; version falls back to `SYNUS_VERSION` when there is no git/stamp (bundle installs) |
| `hermes_cli/gateway.py`, `gateway_runtime_service.py`, `gateway_command_errors.py` | systemd unit base `hermes-gateway` -> `synus-agent` (`synus-agent-<profile>.service`), unit description, journal hint |
| `gateway/platforms/api_server.py` | default model `hermes-agent` -> `synus`; `platform` in `/health` and capabilities; `owned_by`; two prose strings |
| `gateway/platforms/api_server.py` (runtime text) | `_redact_api_error_text` (every error body, `run.failed`, SSE error) and `_invalid_request` pass through `synus_brand.user_text()` |
| `hermes_cli/gateway.py` (`gateway run` banner), `gateway/run_startup.py` (first startup log line) | "Hermes Gateway Starting..." banner and "Starting Hermes Gateway..." journal line come from `synus_brand.print_gateway_banner()` / `gateway_start_message()` |
| `gateway/platforms/api_server_bot_chat.py` | one CLI hint through `synus_brand.cli_text()` |
| `gateway/session_api_turn.py`, `gateway/platforms/api_server_runs.py` | `subagent.*` events from delegated children now reach the run SSE stream and `/subagents` book on gateway-routed API runs: `wire_api_observers`' progress wrapper forwards them to a new `subagent_event_callback` observer sink (registered by `_execute_run`), and sets `accepts_subagent_extras` (SYNUS markers in both files). Test: `tests/gateway/test_api_run_subagent_events.py` |
| `tools/registry.py` | `_bound_error_text` (all tool error text the model sees and may echo) passes through `synus_brand.user_text()` |
| `gateway/run_turn.py`, `gateway/wake.py` | the virtual model name sent to an API server (proxy mode, wake) follows the brand |
| `agent/anthropic_adapter.py`, `agent/auxiliary_client.py`, `agent/client_lifecycle.py` | provider app-attribution headers (`HTTP-Referer`, `X-Title`) and `User-Agent` |
| `plugins/model-providers/{ai-gateway,fireworks,kimi-coding,opencode-zen}/__init__.py`, `plugins/image_gen/openrouter`, `plugins/video_gen/openrouter`, `plugins/web/perplexity/provider.py` | same attribution headers |

## Deployment defaults (what a Synus install gets)

- Dashboard OFF (command refuses). API server is configured by env (`API_SERVER_ENABLED/HOST/PORT/KEY`,
  written by `install_overlay.sh` or synus-link); upstream already binds 127.0.0.1 and refuses to start without a key.
- Approvals: `unattended_mode`, `cron_mode`, `single_query_mode` stay `deny` (upstream defaults, asserted by a test).
- No upstream self-update, no passive update check, no remote model catalog fetch, telemetry off,
  provider attribution headers carry "Synus" and no upstream URL (`SYNUS_SITE_URL` to set one).
- The Nous "free tier" is only created by the desktop welcome flow, which is not in the bundle.

## Intentionally left as upstream (internal; do not rename)

- `HERMES_*` env vars, `X-Hermes-*` headers, `hermes.*` object names in API JSON, `hermes_cli` and other module
  names, `metadata.hermes` in SKILL.md, `.hermes.md` context filename, `hermes` console script.
- Most `hermes <command>` hints in runtime messages (the `synus` script is identical); `--help` is rewritten.
- Codex OAuth headers (`originator: hermes-agent`), pet/debug/azure-detect User-Agents: wire identifiers or rarely used paths.
- Log lines (stderr/journal) can still name Hermes in places. API error bodies and tool error text are branded by
  `synus_brand.user_text()`, which keeps `X-Hermes-*` headers, `HERMES_*` vars and `hermes.*` object names verbatim.
  Not covered: messages the gateway sends to chat platforms, and non-error tool output (could be user data).
- Nous Portal code paths exist (`synus portal`, provider `nous`); they are opt-in and inert unless the user picks them.
- Other bundled skills may mention Hermes in their body (shown only when a skill is loaded; the prompt
  passes through `rebrand_text`). `build_bundle.sh` drops the self-referential skills.
- ui-tui, web dashboard, desktop `apps/`, website, tests, upstream installers and Nous art (`assets/`) are not
  shipped in the bundle, so their branding is not edited.

## Bundle exclusions

See `scripts/synus/build_bundle.sh`: tests, apps, website, ui-tui, web, assets, docker, nix, upstream
scripts (except `whatsapp-bridge`), READMEs/SECURITY/CONTRIBUTING, `skills/autonomous-ai-agents/hermes-agent`
two optional Hermes-specific skills, `plugins/hermes-achievements` (dashboard-only, nothing imports it),
per-plugin `tests/`/`docs/`, every nested `AGENTS.md`, and upstream lint/editor dotfiles. `build_bundle.sh --list`
prints the selection; `tests/synus/test_bundle_contents.py` asserts it. A stub `README.md` replaces the upstream one.
