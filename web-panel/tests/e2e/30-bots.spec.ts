import { test, expect, type Page } from '@playwright/test';

// Phase 1: many named bots, the bot sidebar, each bot's main chat (DM), extra threads,
// settings in the right panel, archive rules and old /chat/<id> links.

const sidebar = (page: Page) => page.getByTestId('bot-sidebar').first();
const row = (page: Page, name: string) => sidebar(page).getByTestId('bot-row').filter({ hasText: name });

async function newBot(page: Page, name: string, label = '') {
	await sidebar(page).getByTestId('sidebar-new').click();
	await page.getByRole('menuitem', { name: 'New bot' }).click();
	const dlg = page.getByRole('dialog', { name: 'New bot' });
	await expect(dlg).toBeVisible();
	await dlg.getByLabel('Name').fill(name);
	if (label) await dlg.getByLabel('Label').fill(label);
	await dlg.getByLabel('Instructions').fill(`You are ${name}. Keep answers short.`);
	await dlg.getByRole('button', { name: 'Create bot' }).click();
	await expect(dlg).toHaveCount(0);
}

test('create a bot, its DM opens, switch bots, rename in settings, archive rules', async ({ page }) => {
	await page.goto('/chat');
	// /chat lands on the default bot's main chat
	await expect(page).toHaveURL(/\/b\/[^/]+$/);
	const defaultUrl = page.url();
	await expect(row(page, 'Nova')).toBeVisible();

	const name = `Quill ${Date.now() % 10000}`;
	await newBot(page, name, 'Research');
	await expect(page).toHaveURL(/\/b\/bot_[^/]+$/);
	const quillUrl = page.url();
	expect(quillUrl).not.toBe(defaultUrl);
	await expect(row(page, name)).toBeVisible();
	await expect(page.getByTestId('chat-bot')).toContainText(name);
	await expect(page.getByLabel('Message')).toHaveAttribute('placeholder', `Message ${name}`);

	// switch to the default bot and back
	await row(page, 'Nova').click();
	await expect(page).toHaveURL(defaultUrl);
	await expect(page.getByTestId('chat-bot')).toContainText('Nova');
	await row(page, name).click();
	await expect(page).toHaveURL(quillUrl);

	// search filters the list
	await sidebar(page).getByLabel('Search bots').fill('quill');
	await expect(row(page, 'Nova')).toHaveCount(0);
	await expect(row(page, name)).toBeVisible();
	await sidebar(page).getByLabel('Search bots').fill('');

	// rename in the right panel settings tab
	await page.getByTestId('chat-bot').click();
	const settings = page.getByTestId('bot-settings-panel');
	await expect(settings).toBeVisible();
	const renamed = `${name} II`;
	await settings.getByTestId('bot-name').getByRole('textbox').fill(renamed);
	await settings.getByRole('button', { name: 'Save' }).click();
	await expect(row(page, renamed)).toBeVisible();
	await expect(page.getByTestId('chat-bot')).toContainText(renamed);

	// archive: the new bot can go, the default bot cannot
	await settings.getByTestId('archive-bot').getByRole('button').click();
	await page.getByRole('dialog').getByRole('button', { name: /Archive/ }).click();
	await expect(page).toHaveURL(defaultUrl);
	await expect(row(page, renamed)).toHaveCount(0);
	await page.getByTestId('chat-bot').click();
	await expect(page.getByTestId('bot-settings-panel')).toContainText('default bot can');
	await expect(page.getByTestId('bot-settings-panel').getByTestId('archive-bot')).toHaveCount(0);
});

test('the hub refuses to archive the default bot', async ({ page }) => {
	await page.goto('/chat');
	await expect(page).toHaveURL(/\/b\/[^/]+$/);
	const id = decodeURIComponent(page.url().split('/b/')[1]!);
	const status = await page.evaluate(async (bid) => {
		const r = await fetch(`/api/bots/${bid}`, { method: 'DELETE', headers: { 'x-synus-csrf': '1' } });
		return r.status;
	}, id);
	expect(status).toBe(409);
});

test('a new thread lives under its bot; the old /chat/<id> link redirects', async ({ page }) => {
	await page.goto('/chat/new');
	await expect(page).toHaveURL(/\/b\/[^/]+\/new$/);
	await page.getByLabel('Message').fill('Write a two line poem about bots');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	const url = new URL(page.url());
	const threadId = url.pathname.split('/').pop()!;

	// the Threads tab lists it
	await page.getByTestId('panel-toggle').click();
	await page.getByRole('tab', { name: /Threads/ }).click();
	await expect(page.getByTestId('threads-tab').locator(`[data-thread-id="${threadId}"]`)).toBeVisible();

	await page.goto(`/chat/${threadId}`);
	await expect(page).toHaveURL(url.pathname);
});

test('mobile: the bot list is the root, a chat is pushed with a back button', async ({ page }) => {
	await page.setViewportSize({ width: 375, height: 812 });
	await page.goto('/bots');
	const root = page.getByTestId('bots-root');
	await expect(root).toBeVisible();
	await root.getByTestId('bot-row').filter({ hasText: 'Nova' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+$/);
	await expect(page.getByTestId('bots-root')).toHaveCount(0);
	await page.getByTestId('back-to-bots').click();
	await expect(page).toHaveURL(/\/bots$/);
	await expect(page.getByTestId('bots-root')).toBeVisible();
});
