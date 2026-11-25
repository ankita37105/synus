import { test, expect } from '@playwright/test';
import { AUTH_STATE } from '../../playwright.config';
import { API_KEY, expectNoSecretsInStorage } from './helpers';

test('signup lands in the app; guided setup (SSH + fingerprint confirm + install, model key, agent name) -> chat', async ({ page }) => {
	await page.goto('/');
	// unauthenticated deep link is guarded
	await page.goto('/chat');
	await expect(page.getByRole('heading', { name: 'Welcome back' })).toBeVisible();
	await expect(page).toHaveURL(/\/login$/);

	await page.goto('/signup');
	await page.getByLabel('Name').fill('E2E Tester');
	await page.getByLabel('Email').fill('e2e@example.com');
	await page.getByLabel('Password').fill('short');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page.getByRole('alert')).toContainText('at least 8 characters');

	await page.getByLabel('Password').fill('correct-horse-battery');
	await page.getByRole('button', { name: 'Sign up' }).click();

	// onboarding is not forced: new users land in the app with a setup checklist
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	const checklist = page.getByTestId('setup-checklist');
	await expect(checklist).toBeVisible();
	await expect(checklist.locator('a[data-done="false"]')).toHaveCount(3);
	await checklist.getByRole('link', { name: 'Guided setup' }).click();
	await expect(page).toHaveURL(/\/onboarding$/);

	// ---- step 1: server over SSH ----
	await expect(page.getByRole('heading', { name: 'Connect your server' })).toBeVisible();
	await page.getByLabel('Name', { exact: true }).fill('E2E VPS');
	await page.getByLabel('Host', { exact: true }).fill('203.0.113.10');
	await page.getByLabel('SSH password').fill('ssh-pass-e2e-1234');
	await page.getByRole('button', { name: 'Connect', exact: true }).click();

	// SSH credentials are wiped from the form as soon as they are submitted
	await expect(page.getByText('SHA256 fingerprint')).toBeVisible();
	const fingerprint = page.locator('p.font-mono.break-all');
	await expect(fingerprint).toHaveText(/\S{10,}/);

	// cannot proceed until the fingerprint is explicitly trusted
	const trust = page.getByRole('button', { name: 'Trust and install' });
	await expect(trust).toBeDisabled();
	await page.getByLabel('It matches. Trust this server.').check();
	await trust.click();

	// install progress
	await expect(page.getByText('Installing dependencies')).toBeVisible();
	await expect(page.getByText('Installing the Synus agent')).toBeVisible();
	await expect(page.locator('pre').filter({ hasText: /Connecting over SSH|apt-get|Downloading agent/ })).toBeVisible();

	// ---- step 1b: verify the server's key fingerprint (nothing can be sealed before this) ----
	const verify = page.getByRole('region', { name: 'Verify this server' });
	await expect(verify).toBeVisible({ timeout: 70_000 });
	await expect(page.getByRole('heading', { name: 'Connect your server' })).toBeVisible(); // still step 1
	await expect(verify).toContainText('sudo synus-link pubkey --fingerprint');
	await expect(verify).toContainText('printed at the end of the install output');
	const nodeFp = (await verify.getByTestId('node-fingerprint').textContent())!.trim();
	expect(nodeFp).toMatch(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/);
	const pin = verify.getByRole('button', { name: 'Verify server' });
	await expect(pin).toBeDisabled();
	// a wrong pasted fingerprint blocks pinning even if the box is ticked
	await verify.getByLabel(/Paste the fingerprint/).fill('AAAA BBBB CCCC DDDD EEEE FFFF GGGG HHHH');
	await expect(verify).toContainText('That doesn’t match');
	await verify.getByLabel('It matches. Trust this server’s key.').check();
	await expect(pin).toBeDisabled();
	// the real fingerprint (any case/spacing) unblocks it
	await verify.getByLabel(/Paste the fingerprint/).fill(nodeFp.toLowerCase().replaceAll(' ', '-'));
	await expect(verify).toContainText('Matches');
	await expect(pin).toBeEnabled();
	await pin.click();

	// pinned: {node_id: pubkey} in localStorage, nothing else about the session
	const pins = await page.evaluate(() => JSON.parse(localStorage.getItem('synus.pins.v1') ?? '{}') as Record<string, string>);
	expect(Object.keys(pins)).toHaveLength(1);
	expect(Object.values(pins)[0]).toMatch(/^[A-Za-z0-9+/]{43}=$/);

	// ---- step 2: model key (only unlocks once the server is online AND verified) ----
	await expect(page.getByRole('heading', { name: 'Add a model key' })).toBeVisible();
	const key = page.getByLabel('API key');
	await key.fill(API_KEY);
	const posted = page.waitForEvent('console', { predicate: (m) => m.text().includes('unlocked a model envelope') });
	await page.getByRole('button', { name: 'Encrypt and save key' }).click();
	await posted;

	// ---- step 3: agent name ----
	await expect(page.getByRole('heading', { name: 'Name your bot' })).toBeVisible();
	await page.getByLabel('Bot name').fill('Nova');
	await page.getByRole('button', { name: 'Finish setup' }).click();

	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await expect(page.getByRole('heading', { level: 1 })).toContainText('Nova');

	// everything done: the checklist says so and can be dismissed for good
	await expect(checklist).toContainText('You’re all set');
	await expect(checklist.locator('a[data-done="true"]')).toHaveCount(3);
	await checklist.getByRole('button', { name: 'Dismiss' }).click();
	await expect(checklist).toHaveCount(0);

	// The mock hub's "database" (in localStorage) holds only hashes, so even the account password
	// must not appear anywhere in browser storage.
	await expectNoSecretsInStorage(page, [API_KEY, 'ssh-pass-e2e-1234', 'correct-horse-battery']);

	// onboarded users are bounced away from /onboarding and /login
	await page.goto('/onboarding');
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.goto('/login');
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);

	await page.context().storageState({ path: AUTH_STATE });
});

test('wrong host fingerprint / bad host surfaces the API error', async ({ browser }) => {
	// separate throwaway user so this does not disturb the saved session
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Second');
	await page.getByLabel('Email').fill('second@example.com');
	await page.getByLabel('Password').fill('correct-horse-battery');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.goto('/onboarding');
	await page.getByLabel('Host', { exact: true }).fill('192.168.1.5');
	await page.getByLabel('SSH password').fill('x');
	await page.getByRole('button', { name: 'Connect', exact: true }).click();
	await expect(page.getByRole('alert')).toContainText(/private and local addresses/i);
	await ctx.close();
});
