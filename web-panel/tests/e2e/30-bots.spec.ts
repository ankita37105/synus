import { test, expect, type Locator, type Page } from '@playwright/test';

// Phase 1: many named bots, the bot sidebar, each bot's main chat (DM), extra threads,
// settings in the right panel, archive rules and old /chat/<id> links.

const sidebar = (page: Page) => page.getByTestId('bot-sidebar').first();
const row = (page: Page, name: string) => sidebar(page).getByTestId('bot-row').filter({ hasText: name });

async function newBot(page: Page, name: string, label = '') {
	await sidebar(page).getByTestId('sidebar-new').click();
	await page.getByRole('menuitem', { name: 'New bot' }).click();
	const dlg = page.getByRole('dialog', { name: 'New bot' });
	await expect(dlg).toBeVisible();
	await dlg.getByTestId('new-bot-manual').click();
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
	await settings.getByTestId('archive-bot').click();
	await page.getByRole('dialog').getByRole('button', { name: /Archive/ }).click();
	await expect(page).toHaveURL(defaultUrl);
	await expect(row(page, renamed)).toHaveCount(0);
	// the bot name toggles the panel: open it only when the archive left it closed
	if (!(await page.getByTestId('bot-settings-panel').isVisible())) await page.getByTestId('chat-bot').click();
	await expect(page.getByTestId('bot-settings-panel')).toContainText('default bot can');
	await expect(page.getByTestId('bot-settings-panel').getByTestId('archive-bot')).toHaveCount(0);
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

test('a chat can be deleted from the sidebar Chats list', async ({ page }) => {
	await page.goto('/chat/new');
	const title = `Delete me ${Date.now() % 100000}`;
	await page.getByLabel('Message').fill(title);
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	const chat = sidebar(page).getByTestId('main-bot-chat').filter({ hasText: title });
	await expect(chat).toBeVisible();
	await chat.hover();
	await sidebar(page).getByRole('button', { name: `Delete chat: ${title}` }).click();
	const dlg = page.getByRole('dialog', { name: 'Delete this chat?' });
	await expect(dlg).toContainText(title);
	await dlg.getByRole('button', { name: 'Delete chat' }).click();
	await expect(dlg).toHaveCount(0);
	await expect(chat).toHaveCount(0);
	await expect(page).toHaveURL(/\/b\/[^/]+\/new$/);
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

test('an archived bot can be restored from Settings > Bots', async ({ page }) => {
	await page.goto('/chat');
	const name = `Ivy ${Date.now() % 10000}`;
	await newBot(page, name);
	await page.getByTestId('chat-bot').click();
	await page.getByTestId('bot-settings-panel').getByTestId('archive-bot').click();
	await page.getByRole('dialog').getByRole('button', { name: /Archive/ }).click();
	await expect(row(page, name)).toHaveCount(0);
	// archived bots are no longer listed in the sidebar
	await expect(sidebar(page).getByTestId('archived-bots')).toHaveCount(0);

	await page.goto('/chat?settings=bots');
	const archived = page.getByTestId('settings-overlay').getByTestId('archived-bots');
	const item = archived.getByTestId('archived-bot-row').filter({ hasText: name });
	await expect(item).toBeVisible();
	await item.getByTestId('restore-bot').click();
	await expect(archived.getByTestId('archived-bot-row').filter({ hasText: name })).toHaveCount(0);
	await expect(row(page, name)).toBeVisible();
});

test('move a bot into a folder, rename the folder, delete it', async ({ page }) => {
	await page.goto('/chat');
	const name = `Moss ${Date.now() % 10000}`;
	await newBot(page, name);

	await sidebar(page).getByTestId('sidebar-new').click();
	await page.getByRole('menuitem', { name: 'New folder' }).click();
	const newDlg = page.getByRole('dialog', { name: 'New folder' });
	await newDlg.getByLabel('Name').fill('Work');
	await newDlg.getByRole('button', { name: 'Create folder' }).click();
	const header = sidebar(page).getByTestId('folder-header').filter({ hasText: 'Work' });
	await expect(header).toBeVisible();

	// move through the bot row's menu
	// (the trigger only shows on hover, so click it forced; retry if a re-render swallowed the click)
	const openMenu = async (trigger: Locator, item: Locator) =>
		expect(async () => {
			if ((await trigger.getAttribute('aria-expanded')) !== 'true') await trigger.click({ force: true });
			await expect(item).toBeVisible({ timeout: 1500 });
		}).toPass();
	const botRow = sidebar(page).locator('[data-bot-id]').filter({ hasText: name });
	const moveTo = page.getByTestId('bot-move-to').filter({ hasText: 'Work' });
	await openMenu(botRow.getByTestId('bot-row-menu'), moveTo);
	await moveTo.click();
	await expect(header).toContainText('1');
	await expect(row(page, name)).toBeVisible();

	// rename, then delete: the bot goes back to Unassigned
	await openMenu(header.getByTestId('folder-menu'), page.getByTestId('folder-rename'));
	await page.getByTestId('folder-rename').click();
	const dlg = page.getByRole('dialog', { name: 'Rename folder' });
	await dlg.getByLabel('Name').fill('Clients');
	await dlg.getByRole('button', { name: 'Save' }).click();
	const renamedHeader = sidebar(page).getByTestId('folder-header').filter({ hasText: 'Clients' });
	await expect(renamedHeader).toBeVisible();

	await openMenu(renamedHeader.getByTestId('folder-menu'), page.getByTestId('folder-delete'));
	await page.getByTestId('folder-delete').click();
	await page.getByRole('dialog', { name: 'Delete folder' }).getByRole('button', { name: 'Delete folder' }).click();
	await expect(renamedHeader).toHaveCount(0);
	await expect(row(page, name)).toBeVisible();
});

test('the + menu opens the New channel dialog', async ({ page }) => {
	await page.goto('/chat');
	await sidebar(page).getByTestId('sidebar-new').click();
	await page.getByRole('menuitem', { name: 'New channel' }).click();
	await expect(page.getByRole('dialog', { name: 'New channel' })).toBeVisible();
});
