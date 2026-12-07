import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

// Per-chat Bypass: the chat runs commands without asking (dangerous ones stay blocked).
// Composer toggle -> one-time confirm -> shown once: the toggle while the options panel is open, the "Bypass on" chip while it is closed.
// Turning it off = click the toggle (or the chip).

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Byron');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('byron-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await expect(page.getByTestId('server-picker')).toContainText('Auto');
	return { ctx, page };
}

const toggle = (page: Page) => page.getByTestId('bypass-toggle');
const confirm = (page: Page) => page.getByTestId('bypass-confirm');
async function closeOptions(page: Page) {
	const btn = page.getByTestId('composer-options');
	if ((await btn.getAttribute('aria-expanded')) === 'true') await btn.click();
	await expect(page.getByTestId('composer-options-panel')).toHaveCount(0);
}
const chip = (page: Page) => page.getByTestId('chip-bypass');

test.describe('Bypass', () => {
	test('turning it on asks first (Cancel and Escape keep it off), then it shows once (toggle or chip) and the toggle clears it', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'bypass-flow@example.com');
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');
		await expect(chip(page)).toHaveCount(0);

		// first time: a confirm; Cancel leaves it off
		await toggle(page).click();
		await expect(confirm(page)).toBeVisible();
		await expect(confirm(page)).toContainText('Run every command without asking?');
		await expect(confirm(page)).toContainText('Dangerous commands are still blocked');
		await confirm(page).getByRole('button', { name: 'Cancel' }).click();
		await expect(confirm(page)).toHaveCount(0);
		await expect(toggle(page)).toBeFocused();
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');

		// Escape closes it too
		await toggle(page).click();
		await expect(confirm(page)).toBeVisible();
		await page.keyboard.press('Escape');
		await expect(confirm(page)).toHaveCount(0);
		await expect(toggle(page)).toBeFocused();
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');

		// confirm: on, remembered for next time
		await toggle(page).click();
		await page.getByTestId('bypass-confirm-yes').click();
		await expect(confirm(page)).toHaveCount(0);
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
		expect(await page.evaluate(() => localStorage.getItem('synus.bypassConfirmed'))).toBe('1');

		// the new chat is created with Bypass already on
		await page.getByLabel('Message').fill('Say hello and tell me what you can do');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		await closeOptions(page);
		await expect(chip(page)).toBeVisible(); // panel closed: only the chip
		await expect(toggle(page)).toHaveCount(0);
		await openComposerOptions(page);
		await expect(chip(page)).toHaveCount(0); // panel open: only the toggle
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');

		// Turn off with the toggle
		await toggle(page).click();
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');

		// already confirmed once: the composer toggle now switches it on at once, and off again
		await toggle(page).click();
		await expect(confirm(page)).toHaveCount(0);
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
		await toggle(page).click();
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');
		await ctx.close();
	});

	test('Bypass is per chat: a new chat starts with it off', async ({ browser }) => {
		test.setTimeout(120_000);
		const { ctx, page } = await setup(browser, 'bypass-perchat@example.com');
		await toggle(page).click();
		await page.getByTestId('bypass-confirm-yes').click();
		await page.getByLabel('Message').fill('Say hello');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		await closeOptions(page);
		await expect(chip(page)).toBeVisible();

		await page.getByRole('link', { name: 'New chat' }).first().click();
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
		await openComposerOptions(page);
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'false');
		await closeOptions(page);
		await expect(chip(page)).toHaveCount(0);
		await ctx.close();
	});

	test('with Bypass on, a Deep run that would ask before publishing goes straight through', async ({ browser }) => {
		test.setTimeout(150_000);
		const { ctx, page } = await setup(browser, 'bypass-run@example.com');
		await page.getByRole('radio', { name: 'Deep' }).click();
		await toggle(page).click();
		await page.getByTestId('bypass-confirm-yes').click();
		await expect(toggle(page)).toHaveAttribute('aria-pressed', 'true');
		await page.getByLabel('Message').fill('Create a mobile game inspired by Tetris');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		await closeOptions(page);
		await expect(chip(page)).toBeVisible();

		// it publishes and finishes without ever showing an approval
		await expect(page.getByText(/It's live on your server/)).toBeVisible({ timeout: 90_000 });
		await expect(page.getByText('Needs your approval')).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Allow once' })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 30_000 });
		await ctx.close();
	});
});
