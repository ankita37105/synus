import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

// Shared memory (/memory) and the team notes on a mission, against the mock (src/lib/api/mock/memory.ts):
// ~60 memories on 3 servers, 25 entities with edges, and a notes board seeded on first read.

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Mem');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('memory-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	return { ctx, page };
}

const rows = (page: Page) => page.getByTestId('memory-list').last().getByTestId('memory-row');

test.describe('shared memory', () => {
	test('the sidebar opens Memory; search, an entity graph and delete work', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'memory-page@example.com');
		await page.goto('/chat/new');
		await page.getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Memory' }).click();
		await expect(page).toHaveURL(/\/memory$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Memory' })).toBeVisible();
		await expect(rows(page)).toHaveCount(50); // hub default limit
		await expect(page.getByTestId('memory-meta').first()).toContainText(/atlas|birch|cedar/);

		// search narrows the list to matching memories
		await page.getByTestId('memory-search').fill('Stripe');
		await expect(page.locator('#mem-results')).toHaveText(/^\s*\d+ memor(y|ies)\s*$/);
		await expect.poll(async () => rows(page).count()).toBeLessThan(15);
		const n = await rows(page).count();
		expect(n).toBeGreaterThan(0);
		for (const t of await rows(page).allTextContents()) expect(t.toLowerCase()).toContain('stripe');

		// an entity opens its neighbour graph with the linked memories
		await page.getByTestId('entity-chip').filter({ hasText: 'Stripe' }).first().click();
		const panel = page.getByTestId('entity-panel');
		await expect(panel).toBeVisible();
		await expect(panel.getByRole('heading', { level: 2, name: /Stripe/ })).toBeVisible();
		await expect(panel.getByTestId('neighbour-graph')).toBeVisible();
		await expect(panel.getByTestId('graph-node').first()).toBeVisible();
		await expect(panel.getByTestId('memory-row').first()).toBeVisible();

		// delete one memory (asks first), it leaves the list
		const first = rows(page).first();
		const text = (await first.locator('p').first().textContent())!.trim();
		await first.hover();
		await first.getByTestId('memory-delete').click();
		const dialog = page.getByRole('dialog');
		await expect(dialog).toContainText('Delete this memory?');
		await dialog.getByRole('button', { name: 'Delete' }).click();
		await expect(dialog).toHaveCount(0);
		await expect(rows(page)).toHaveCount(n - 1);
		await expect(page.getByTestId('memory-list').getByText(text, { exact: true })).toHaveCount(0);

		await ctx.close();
	});

	test('a mission shows its team notes', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'memory-notes@example.com');
		await page.goto('/chat/new');
		await openComposerOptions(page);
		await expect(page.getByTestId('server-picker')).toContainText('Auto');
		const keep = page.getByTestId('keep-working');
		await expect(keep).toHaveAttribute('aria-pressed', 'false');
		await keep.click();
		await expect(keep).toHaveAttribute('aria-pressed', 'true');
		const goal = 'Get the shop relaunch ready and keep the release notes current';
		const send = page.getByRole('button', { name: 'Send' });
		// the composer can still be settling (draft restore) right after load: fill until Send is on
		await expect(async () => {
			await page.getByLabel('Message').fill(goal);
			await expect(send).toBeEnabled({ timeout: 1_000 });
		}).toPass();
		await send.click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);

		const notes = page.getByTestId('mission-bar').getByTestId('team-notes');
		await expect(notes).toBeVisible();
		const toggle = notes.getByTestId('team-notes-toggle');
		await expect(toggle).toHaveText(/Team notes \(\d+\)/);
		await expect(toggle).toHaveAttribute('aria-expanded', 'false');
		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-expanded', 'true');
		const list = notes.getByTestId('team-notes-list');
		await expect(list.getByRole('listitem').first()).toBeVisible();
		await expect(list).toContainText('checkout-helper');
		await ctx.close();
	});
});
