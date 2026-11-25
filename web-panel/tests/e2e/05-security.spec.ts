import { test, expect, type Page } from '@playwright/test';
import { API_KEY, expectNoSecretsInStorage } from './helpers';

// The mock hub installs window.__synusMock lazily, on the first API call.
async function mockReady(page: Page) {
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
}

/** Call the mock hub exactly like the app's fetch layer would, with chosen headers. */
async function rawCall(page: Page, method: string, path: string, headers: Record<string, string>, body?: unknown) {
	return page.evaluate(
		async ([m, p, h, b, url]) => {
			const mod = await import(/* @vite-ignore */ url);
			const res = await mod.mockFetch(p as string, {
				method: m as string,
				headers: h as Record<string, string>,
				...(b === undefined ? {} : { body: JSON.stringify(b) })
			});
			const text = await res.text();
			return { status: res.status, body: text ? JSON.parse(text) : null };
		},
		[method, path, headers, body, '/src/lib/api/mock.ts'] as const
	);
}

test('auth is cookie-only: no session token in any JS-readable storage', async ({ page }) => {
	await page.goto('/chat?settings=security');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=security$/); // /chat lands on the default bot first
	await expect(page.getByRole('heading', { name: 'Active sessions' })).toBeVisible();
	await mockReady(page);

	const token = await page.evaluate(() => document.cookie.match(/(?:^|; )synus_session=([^;]*)/)?.[1] ?? '');
	expect(token.length).toBeGreaterThan(10); // the (mock) cookie is what authenticates us

	const stores = await page.evaluate(() => JSON.stringify({ local: { ...localStorage }, session: { ...sessionStorage } }));
	expect(stores).not.toContain(decodeURIComponent(token));
	expect(stores).not.toContain(token);
	const keys = await page.evaluate(() => Object.keys(localStorage));
	expect(keys).not.toContain('synus.session');
	for (const k of keys) expect(k).not.toMatch(/token|session/i);

	// the stand-in hub DB holds hashes only: no plaintext password, no raw session token
	const db = await page.evaluate(() => (window as unknown as { __synusMock: { dbDump(): string } }).__synusMock.dbDump());
	expect(db).toContain('pbkdf2$');
	expect(db).not.toContain('correct-horse-battery');
	expect(db).not.toContain(decodeURIComponent(token));
	await expectNoSecretsInStorage(page, ['correct-horse-battery', API_KEY]);
});

test('every mutation needs the X-Synus-CSRF header; reads do not', async ({ page }) => {
	await page.goto('/chat?settings=security');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=security$/); // /chat lands on the default bot first
	await expect(page.getByRole('heading', { name: 'Active sessions' })).toBeVisible();
	await mockReady(page);

	const noHeader = await rawCall(page, 'POST', '/api/threads', {}, {});
	expect(noHeader.status).toBe(403);
	expect(noHeader.body.error.code).toBe('csrf_rejected');
	const del = await rawCall(page, 'DELETE', '/api/sessions/nope', {});
	expect(del.status).toBe(403);
	const read = await rawCall(page, 'GET', '/api/sessions', {});
	expect(read.status).toBe(200);
	const withHeader = await rawCall(page, 'DELETE', '/api/sessions/nope', { 'X-Synus-CSRF': '1' });
	expect(withHeader.status).toBe(404); // got past the CSRF gate

	// and the app itself always sends it: a UI mutation works end to end
	await page.getByTestId('settings-nav-general').click();
	await page.getByLabel('Current password').fill('wrong-password-123');
	await page.getByLabel('New password', { exact: true }).fill('another-pass-1234');
	await page.getByLabel('Confirm new password').fill('another-pass-1234');
	await page.getByRole('button', { name: 'Change password' }).click();
	await expect(page.getByRole('alert')).toContainText('current password is incorrect'); // reached the hub, not csrf_rejected
});

test('sealed envelope: browser-generated id, full metadata, re-seal shows what the server will be told', async ({ page }) => {
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await expect(page.getByTestId('settings-title')).toHaveText('Models');
	await mockReady(page);

	// A new key: capture the id the browser POSTs (the mock only accepts an id that matches the envelope).
	await page.getByLabel('Label').fill('Envelope test');
	await page.getByLabel('API key').fill(API_KEY);
	await page.getByRole('textbox', { name: 'Default model' }).fill('claude-test-1');
	await page.getByRole('button', { name: 'Encrypt and save key' }).click();
	await expect(page.getByText('Key saved and locked to your server.')).toBeVisible();

	const info = await page.evaluate(async () => {
		const m = (window as unknown as { __synusMock: { nodes(): unknown[] } }).__synusMock;
		const raw = JSON.parse(localStorage.getItem('synus.mock.state') ?? '{}') as { secrets: { id: string; label: string }[] };
		const s = raw.secrets.find((x) => x.label === 'Envelope test')!;
		return { id: s.id, nodes: m.nodes().length };
	});
	expect(info.id).toMatch(/^[A-Za-z0-9_-]{22}$/); // generated in the browser, base64url
	const env = await page.evaluate(
		(id) => (window as unknown as { __synusMock: { openedEnvelope(id: string): Record<string, unknown> | null } }).__synusMock.openedEnvelope(id),
		info.id
	);
	expect(env).toMatchObject({
		v: 1,
		id: info.id,
		kind: 'model',
		label: 'Envelope test',
		provider: 'anthropic',
		default_model: 'claude-test-1'
	});
	expect(typeof env!.ts).toBe('number');
	expect(Math.abs((env!.ts as number) - Date.now() / 1000)).toBeLessThan(120);
	expect(JSON.stringify(env)).not.toContain(API_KEY);

	// Re-seal ("Replace"): metadata is shown for confirmation and the full envelope is rebuilt.
	const row = page.locator('li', { hasText: 'Envelope test' });
	await row.getByRole('button', { name: 'Replace' }).click();
	const dlg = page.getByRole('dialog').last();
	const meta = dlg.locator('dl[aria-label="What the server will be told"]');
	await expect(meta).toContainText('Provider');
	await expect(meta).toContainText('anthropic');
	await expect(meta).toContainText('claude-test-1');
	await dlg.getByLabel('API key').fill(API_KEY + '-rotated');
	await dlg.getByRole('button', { name: 'Encrypt and save' }).click();
	await expect(page.getByText(/Locked to E2E VPS/)).toBeVisible();
	const env2 = await page.evaluate(
		(id) => (window as unknown as { __synusMock: { openedEnvelope(id: string): Record<string, unknown> | null } }).__synusMock.openedEnvelope(id),
		info.id
	);
	expect(env2).toMatchObject({ v: 1, id: info.id, kind: 'model', label: 'Envelope test', provider: 'anthropic', default_model: 'claude-test-1' });
	await expectNoSecretsInStorage(page, [API_KEY, API_KEY + '-rotated']);

	// clean up so later specs see the original list
	await row.getByRole('button', { name: 'Delete Envelope test' }).click();
	await page.getByRole('dialog').last().getByRole('button', { name: 'Delete' }).click();
	await expect(page.locator('li', { hasText: 'Envelope test' })).toHaveCount(0);
});

test('custom provider: plain http base URLs are refused with a clear message', async ({ page }) => {
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await page.getByLabel('Provider', { exact: true }).selectOption('custom');
	await page.getByLabel('API key').fill('sk-custom-never-sent');
	await page.getByRole('textbox', { name: 'Default model' }).fill('local-model');
	await page.getByLabel('Base URL').fill('http://llm.example.com/v1');
	await page.getByRole('button', { name: 'Encrypt and save key' }).click();
	await expect(page.getByRole('alert')).toContainText('must use https');
	await page.getByLabel('Base URL').fill('https://llm.example.com/v1');
	await page.getByRole('button', { name: 'Encrypt and save key' }).click();
	await expect(page.getByText('Key saved and locked to your server.')).toBeVisible();
	const env = await page.evaluate(() => {
		const raw = JSON.parse(localStorage.getItem('synus.mock.state') ?? '{}') as { secrets: { id: string; meta: { provider: string } }[] };
		const s = raw.secrets.find((x) => x.meta.provider === 'custom')!;
		return (window as unknown as { __synusMock: { openedEnvelope(id: string): Record<string, unknown> | null } }).__synusMock.openedEnvelope(s.id);
	});
	expect(env).toMatchObject({ provider: 'custom', base_url: 'https://llm.example.com/v1', default_model: 'local-model' });
	// remove it again
	const row = page.locator('li', { hasText: 'Custom (OpenAI-compatible)' });
	await row.getByRole('button', { name: /^Delete / }).click();
	await page.getByRole('dialog').last().getByRole('button', { name: 'Delete' }).click();
	await expect(row).toHaveCount(0);
});

test('pin mismatch: a changed node key blocks sealing and shows a red warning until re-verified', async ({ page }) => {
	await page.goto('/servers');
	await expect(page.getByTestId('verified')).toBeVisible(); // pinned during onboarding
	await mockReady(page);
	const nodeId = await page.evaluate(() => (window as unknown as { __synusMock: { nodes(): { id: string }[] } }).__synusMock.nodes()[0]!.id);

	// the hub starts reporting another public key for this node
	await page.evaluate((id) => (window as unknown as { __synusMock: { rotateNodeKey(id: string): Promise<void> } }).__synusMock.rotateNodeKey(id), nodeId);

	const warn = page.getByRole('region', { name: 'Server key changed' });
	await expect(warn).toBeVisible();
	await expect(warn.getByRole('alert')).toContainText('This server’s key changed');
	await expect(warn).toContainText('Synus is not sending anything');
	await expect(page.getByTestId('verified')).toHaveCount(0);

	// nothing can be sealed to it: the key form is replaced by a notice
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await expect(page.getByText('A server’s key changed')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Encrypt and save key' })).toHaveCount(0);
	await page.goto('/chat?settings=vault');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=vault$/); // /chat lands on the default bot first
	await expect(page.getByTestId('settings-title')).toHaveText('Vault');
	await expect(page.getByRole('button', { name: 'Encrypt and save login' })).toHaveCount(0);

	// the old pin is untouched until the user explicitly trusts the new key
	const pinned = await page.evaluate((id) => JSON.parse(localStorage.getItem('synus.pins.v1') ?? '{}')[id] as string, nodeId);
	const reported = await page.evaluate((id) => JSON.parse(localStorage.getItem('synus.mock.state') ?? '{}').nodes.find((n: { id: string }) => n.id === id).pubkey as string, nodeId);
	expect(pinned).not.toBe(reported);

	await page.goto('/servers');
	const region = page.getByRole('region', { name: 'Server key changed' });
	await region.getByLabel('It matches. Trust this server’s key.').check();
	await region.getByRole('button', { name: 'Trust the new key' }).click();
	await expect(page.getByTestId('verified')).toBeVisible();
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await expect(page.getByRole('button', { name: 'Encrypt and save key' })).toBeVisible();
});
