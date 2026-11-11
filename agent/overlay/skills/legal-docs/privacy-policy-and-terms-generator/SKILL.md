---
name: privacy-policy-and-terms-generator
description: "Generate a privacy policy, terms of service and cookie notice from an audit of what an app actually collects. Use before launching a site or app."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [legal, privacy-policy, terms-of-service, gdpr, ccpa, cookies, compliance]
    related_skills: [contract-drafting-assistant, document-redline-compare, fullstack-webapp]
---

# Privacy policy and terms generator

Use when a website, web app, mobile app or SaaS needs a privacy policy, terms of service (ToS), cookie notice, or acceptable-use policy, or when existing ones are out of date with what the product does.

**Not legal advice.** Output is a draft grounded in the product's real data flows. Recommend review by a lawyer, especially for children's data, health/financial data, or EU/UK/California users at scale. Never claim the result makes the user "GDPR compliant".

## 1. Inputs to ask for
- Operator: legal entity name, country, contact email/address, DPO or EU/UK representative if any.
- Product: URL(s), what it does, who uses it (consumers / businesses), minimum age.
- Where users are (sets the regimes: GDPR/UK GDPR, CCPA/CPRA, LGPD, PIPEDA, DPDP India, etc.).
- Paid features, subscriptions, refunds, free trials (ToS); user-generated content; dispute venue.
- Effective date and whether this replaces an earlier version (keep old versions).

## 2. Audit what is actually collected (do this, do not just ask)
A policy that does not match reality is worse than none. If the code is under `~/synus/projects/<slug>/`:
```bash
cd ~/synus/projects/<slug>
# third-party SDKs and services
jq -r '(.dependencies // {}), (.devDependencies // {}) | keys[]' package.json 2>/dev/null | grep -Ei 'analytics|sentry|stripe|posthog|mixpanel|segment|firebase|supabase|auth|mail|resend|sendgrid|intercom|hotjar|clerk|openai|anthropic'
grep -rEil --exclude-dir=node_modules --exclude-dir=.git --include='*.js' --include='*.ts' --include='*.tsx' --include='*.jsx' --include='*.html' --include='*.py' \
  'google-analytics|gtag\(|googletagmanager|facebook\.net|plausible|umami|hotjar|clarity\.ms|stripe\.com|recaptcha' . | head
# what personal fields are stored
grep -rEn --exclude-dir=node_modules --include='*.sql' --include='*.prisma' --include='*.py' --include='*.ts' \
  'email|phone|address|birth|ip_?addr|location|first_?name|last_?name' . | head -40
python3 -c "import tomllib;d=tomllib.load(open('pyproject.toml','rb'));print(*d.get('project',{}).get('dependencies',[]),sep='\n')" 2>/dev/null
```
For a live site, check cookies and third-party requests (Playwright, headless):
```bash
uv run --with playwright python - <<'PY'
import asyncio
from urllib.parse import urlsplit
from playwright.async_api import async_playwright
URL = "https://example.com"   # the user's own site only
async def main():
    async with async_playwright() as p:
        b = await p.chromium.launch(); pg = await b.new_page(); hosts = set()
        pg.on("request", lambda r: hosts.add(urlsplit(r.url).hostname or r.url[:20]))
        await pg.goto(URL, wait_until="networkidle")
        for c in await pg.context.cookies(): print("cookie", c["name"], c["domain"], c.get("expires"))
        print("third-party hosts:", sorted(hosts)); await b.close()
asyncio.run(main())
PY
```
(First run: `uv run --with playwright playwright install chromium`; missing system libraries need `sudo "$(command -v uv)" run --with playwright playwright install-deps chromium`, ask first.)

Write `data-inventory.md`: for each data category -> source, purpose, legal basis (GDPR), retention, recipients/processors, transfer outside the user's region, whether it is "sold/shared" (CCPA). Ask the user to confirm it.

## 3. Draft
Start from an open baseline and adapt, rather than generic generator output:
- Automattic legal docs (CC BY-SA 4.0): https://github.com/Automattic/legalmattic
- Basecamp policies (CC BY 4.0): https://github.com/basecamp/policies
Keep the licence's attribution requirement and note it in NOTES.md.

Privacy policy sections: who we are and contact; data we collect (by category, from the inventory); how and why we use it (+ legal basis); cookies and similar tech; sharing and processors (named or by category); international transfers and safeguards; retention; security; user rights and how to exercise them (access, deletion, correction, portability, objection, opt out of sale/sharing, "Do Not Sell or Share" if CCPA applies); children; changes to the policy; effective date.

ToS sections: acceptance; eligibility/age; accounts; acceptable use; user content and licence; IP; payments, renewals, cancellation and refunds (mirror what the checkout actually does); third-party services; disclaimers; limitation of liability; indemnity; termination; governing law and disputes (consumer protections may override arbitration/venue clauses); changes; contact.

Plain language, short paragraphs, second person. Write in markdown under `~/synus/projects/<slug>/legal/` (`privacy.md`, `terms.md`, `cookies.md`), then render to the app's format (MDX page, HTML via `pandoc -s privacy.md -o privacy.html`).

## 4. Wire it into the product (if it is the user's code)
- Footer links to /privacy and /terms on every page; link from signup and checkout.
- Cookie consent only if non-essential cookies exist; prefer removing them or using cookieless analytics (Plausible/Umami self-hosted). If a banner is needed, use an open-source one (e.g. `vanilla-cookieconsent` from npm) with reject as easy as accept and no non-essential scripts before consent.
- A working contact or data-request address that someone actually reads.

## Quality bar / definition of done
- Every third-party host/SDK found in the audit appears in the policy (or is removed from the product); nothing listed that the product does not do.
- Effective date set; previous version archived (`legal/archive/privacy-YYYY-MM-DD.md`) with a redline (`document-redline-compare`).
- Pages reachable: `curl -s -o /dev/null -w '%{http_code}' https://<host>/privacy` returns 200.
- No placeholder left (`grep -n '\[\[' legal/*.md` empty); contact details real.
- Summary: files/URLs, regimes considered, items needing a lawyer or a user decision.

## Pitfalls
- Copying another company's policy verbatim: copyright problem and factually wrong. Use openly licensed bases only.
- Forgetting server logs (IP addresses), error tracking (Sentry), email providers, payment processors, and AI APIs that receive user content.
- Promising things the product does not do ("we never share data", "deleted within 24h").
- Under-13 (US) / under-16 (some EU states) users trigger COPPA/GDPR-K style rules; escalate to a lawyer.
- App stores require a privacy URL and data-safety/nutrition-label answers that must match the policy.

## Safety
- Audit only sites and code the user owns or controls. Respect robots.txt and rate limits.
- Publishing or replacing live legal pages is public and affects users: ask before deploying; some regimes require notifying users of material changes.
- Never include vault secrets, internal hostnames, or API keys in policy text or audit outputs.
