---
name: testing
description: "Add and run unit, integration and end-to-end (Playwright) tests; decide what to test and prove the app works."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [testing, pytest, vitest, playwright, e2e, tdd]
    related_skills: [debugging, code-review, fullstack-webapp]
---

# Testing

## What to test (priority)
1. The core user flow end to end (one E2E test per main flow).
2. Business rules and calculations (unit tests, table-driven).
3. API contracts: status codes, validation errors, authz.
4. Past bugs (regression).
Skip: framework internals, trivial getters, pixel-perfect snapshots.

## Commands
- Python: `uv run pytest -q -x --maxfail=3`; coverage `uv run pytest --cov=<pkg> --cov-report=term-missing`.
- JS/TS: `npx vitest run` (or `npm test`); add `vitest` if absent.
- Fast first: unit < integration < E2E. Run the narrow test while iterating, the full suite before finishing.

## Playwright E2E
```bash
npm i -D @playwright/test && npx playwright install --with-deps chromium   # --with-deps needs root; else: npx playwright install chromium
```
```ts
import { test, expect } from '@playwright/test';
test('signup and see dashboard', async ({ page }) => {
  await page.goto('http://127.0.0.1:3000');
  await page.getByRole('link', { name: 'Sign up' }).click();
  await page.getByLabel('Email').fill('test@example.com');
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByRole('heading', { name: 'Dashboard' })).toBeVisible();
});
```
Use role/label locators, not CSS chains; no fixed sleeps (use `expect` auto-wait); isolate data per test; `page.screenshot({ path })` on failure; headless on the VPS. Mobile: `use: { ...devices['Pixel 7'] }`.

## Quality bar
- A test must be able to fail: confirm it is red when the feature is broken (comment out the fix or flip an assertion once).
- Deterministic: no network to third parties (mock), freeze time, seed random.
- Tests run from a clean checkout with one command, documented in the README.
- Report: counts passed/failed/skipped, coverage if measured, and what is untested.
