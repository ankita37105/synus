# Synus connector catalog

`catalog.json` lists the MCP servers ("connectors") that Synus can offer to users: Gmail, Slack, GitHub, Notion, Stripe, HubSpot, and so on. Each entry says how to reach the server (a hosted URL, or a command to run on the user's node), how it authenticates, and how to keep its access to a minimum.

- `catalog.json` holds verified entries only. Synus loads this file.
- `unverified.json` holds candidates whose URL, package or auth method could not be confirmed. Synus does not load it. Review an entry, confirm it, and then move it into `catalog.json`.

Version: `2026-11-11b`. Total: **210 connectors** (plus 3 unverified candidates).

## File format

```json
{ "version": "2026-11-11b", "connectors": [ { ... }, ... ] }
```

Entries are sorted by `category`, then by `name`.

### Fields

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | Unique, kebab-case (`[a-z0-9]+(-[a-z0-9]+)*`). Stable key; never rename it. |
| `name` | yes | Display name. |
| `category` | yes | One of the categories listed below. |
| `description` | yes | What the connector does, 140 characters or fewer. |
| `kind` | yes | `remote_oauth`: a hosted MCP server; the user signs in with OAuth. `remote_key`: a hosted MCP server that takes an API key or token in a header. `node_local`: a stdio server that Synus runs on the user's node. |
| `mcp_url` | remote kinds | An `https://` Streamable HTTP endpoint. Placeholders in `<...>` or `{...}` mean the user has to fill in their own value. |
| `url_template` | no | `true` when `mcp_url` contains placeholders (per-tenant or per-instance URLs). The UI must ask the user for those values. |
| `auth_header` | no | The header that carries the key, such as `Authorization` or `x-api-key`. For `remote_oauth` entries, it is the header for an optional key fallback. |
| `key_label` | no | Tells the user where to get the key and what format it takes (`Bearer <token>`, `Token token=<key>`, `ApiKey <key>`, ...). |
| `package` | node_local | An npm, PyPI, Docker or source package, or a binary. |
| `command` | node_local | The launch command. It defaults to read-only flags where the server has them. |
| `env` | no | Environment variables that the vault fills in for `node_local` servers. |
| `docs_url` | yes | The vendor's setup documentation. |
| `maintainer` | yes | `official vendor (...)` or `community (...)`. |
| `license` | no | `vendor-hosted` for SaaS endpoints; otherwise the SPDX id of the package. |
| `verified` | yes | Always `true` in `catalog.json`. |
| `aliases` | no | Other product names covered by the same server, for search (for example `jira`, `confluence` and `bitbucket` on `atlassian-rovo`). |
| `notes` | no | Setup caveats: DCR support, required admin steps, regional endpoints, least-privilege scopes, deprecations. |

## Adding an entry

1. Get the URL or package from the vendor's own docs. Third-party directories are not enough; an entry backed only by them goes in `unverified.json`.
2. Choose a unique kebab-case `id` and one of these categories: Email & Calendar, Docs & Storage, Project Management, Developer, Communication, CRM & Support, Commerce & Finance, Marketing & Analytics, Data & Search, Automation, Cloud & Infra, Social & Content, Design & Media, HR & Legal, Knowledge & Learning, Travel & Lifestyle, Other.
3. Keep `description` to 140 characters or fewer. Remote kinds need an `https://` `mcp_url`. `node_local` needs both `package` and `command`.
4. For a hosted URL, probe it with `curl -s -o /dev/null -w '%{http_code}' <url>`. A response of 401, 405 or 406, or a JSON-RPC auth error from an `initialize` POST, still shows that the endpoint exists. A DNS failure or connection error means the URL is wrong.
5. Prefer least privilege. Use a read-only URL or flag where one exists, and record the minimal scopes in `notes`.
6. Do not add a second entry for a server that is already listed (same `kind` and same `mcp_url`). Add `aliases` to the existing entry instead.
7. Keep the array sorted by category, then by name.

## Counts

### By category

| Category | Count |
|---|---|
| Automation | 15 |
| CRM & Support | 13 |
| Cloud & Infra | 10 |
| Commerce & Finance | 20 |
| Communication | 14 |
| Data & Search | 16 |
| Design & Media | 13 |
| Developer | 16 |
| Docs & Storage | 11 |
| Email & Calendar | 3 |
| HR & Legal | 12 |
| Knowledge & Learning | 12 |
| Marketing & Analytics | 15 |
| Other | 10 |
| Project Management | 14 |
| Social & Content | 13 |
| Travel & Lifestyle | 3 |
| **Total** | **210** |

### By kind

| Kind | Count |
|---|---|
| remote_oauth | 124 |
| remote_key | 30 |
| node_local | 56 |

## Validation log (2026-11-11)

- 148 input entries: 137 verified and 11 unverified (the unverified ones are in `unverified.json`).
- 5 verified duplicates were dropped because they point at the same server as another entry: `confluence-atlassian` and `atlassian-bitbucket` (both now covered by `atlassian-rovo`), plus `cloudflare-mcp`, `vercel-mcp` and `sentry-mcp`.
- 2 descriptions were shortened to fit the 140-character limit. The Elasticsearch URL template was rewritten to start with `https://`.
- 10 hosted URLs, chosen at random, were probed. All of them resolved: coda, hubspot, github, brevo, evernote and pagerduty returned 401; tavily returned 405; shortcut returned 405 to GET and 204 to OPTIONS; similarweb returned 200; mandrill returned 200 to OPTIONS and a JSON-RPC "Bearer required" error to an `initialize` POST. None were dropped.

## Validation log (2026-11-11b)

- 79 new verified entries came in and 78 were added. `dropbox-sign` uses the same server as `dropbox` (same kind and `mcp_url`), so `Dropbox Sign` and `HelloSign` became aliases on `dropbox` instead.
- Category names were changed to the standard list: `Social media & content` became Social & Content, `HR, legal & operations` became HR & Legal, and `Knowledge, notes & learning` became Knowledge & Learning. `kiwi-flights`, `booking-com` and `paytm-travel` moved to Travel & Lifestyle.
- `zoho-mcp` got an `https://` prefix on its URL template. The `moodle` `auth_header` changed to `Authorization`, with the `Bearer <token>` format moved into `key_label`.
- 8 entries left `unverified.json` because they are now verified: activepieces-mcp, workato-mcp, discord, pipedrive, browserbase, hugging-face and airtable, plus zoho-crm, which `zoho-mcp` now covers.
- 10 new hosted URLs were probed and all of them resolved: buffer, webflow, miro, elevenlabs, swiggy-food, gusto, readwise, ticktick, typeform and calendly returned 401 to an `initialize` POST (GET gave 401 or 405).
