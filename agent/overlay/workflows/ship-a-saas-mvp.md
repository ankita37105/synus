# Workflow: ship a SaaS MVP

**Purpose:** go from a SaaS idea to a live, legally minimal MVP (auth, one core feature, optional payments, landing page) on the user's VPS.
**Skills:** plan-and-execute, postgres-schema-design, fullstack-webapp, api-backend, testing, landing-page-copy, privacy-policy-and-terms-generator, web-app-security-headers-check, vps-deploy-caddy or docker-compose-app, domain-ssl-setup, backups, progress-reporting.
**Trigger:** on demand. Extends `build-and-ship-app.md` with product, legal and launch steps.

## Inputs
Idea and target customer; the ONE core job the product does; pricing idea (free, one paid plan); sign-up method (email, OAuth); payments provider and whether it is in test mode; domain; brand name and tone; support email. Ask only what blocks you; state assumptions for the rest.

## Steps
1. **Scope**: `~/synus/projects/<slug>/PLAN.md` with success criteria (live URL, sign-up to core action works, tests pass, backup exists) and a "not in MVP" list. Check capacity (`df -h /`, `free -m`, `command -v docker caddy node`).
2. **Data model**: design tables with `postgres-schema-design`; write migrations; commit.
3. **Build** in slices with `fullstack-webapp` and `api-backend`: auth, core feature, account page, then billing (test mode only). Delegate independent parts (UI, API, tests, landing page) with self-contained briefs; review the output yourself.
4. **Landing page**: copy with `landing-page-copy`, one clear call to action, pricing section.
5. **Legal**: draft privacy policy and terms with `privacy-policy-and-terms-generator`. They are drafts: mark them as such and recommend a lawyer review before real customers.
6. **Test**: unit tests plus one Playwright E2E (sign up, core action, sign out). Run `web-app-security-headers-check` on staging.
7. **Deploy** to staging on loopback behind Caddy; verify from outside.
8. **Protect**: `backups` for the database, `website-uptime-watch` if the user agrees.
9. **Go live**: switch payments from test to live keys (vault label only), point the domain, announce nothing.

## Checkpoints (stop and ask)
- Before any paid API, domain purchase, or payments in live mode.
- Before DNS changes (give exact records), opening ports, or the first public exposure.
- Before sending any email to real users or posting the launch publicly.
- Before collecting personal data beyond email and name.

## Definition of done
Live HTTPS URL; a fresh user can sign up and complete the core action; tests green; headers check has no high findings; backup restored once in a test; legal pages linked and marked as drafts; NOTES.md covers run, deploy, rollback, port, service name.

## Report
Result and URL; stack; what works end to end (one line of evidence); billing mode; open risks (legal review, live payments, scaling); costs; recommended next step (first 10 users).
