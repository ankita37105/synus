import { test, expect, type BrowserContext, type Page } from '@playwright/test';

// Phase 3 channels (docs/specs/PHASE3-BOT-MESSAGING.md section 6) against the mock: create a
// channel, add / remove members, change the lead, the cap of 6, @mention routing and the lead
// answering when nobody is named.

type Hooks = { fastOnboard(): Promise<void>; seedHelperBots(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

test.describe.configure({ mode: 'serial' });
let ctx: BrowserContext;
let page: Page;

test.beforeAll(async ({ browser }) => {
	ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Cleo');
	await page.getByLabel('Email').fill('channels@example.com');
	await page.getByLabel('Password').fill('cleo-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await mock(page, (m) => m.seedHelperBots());
	await page.goto('/chat');
});
test.afterAll(async () => {
	await ctx.close();
});

const member = (name: string) => page.getByTestId('channel-member').filter({ hasText: name });
const line = (l: string) => page.locator(`[data-testid="timeline-system-line"][data-line="${l}"]`);
async function memberAction(name: string, action: 'make-lead' | 'remove') {
	await member(name).getByTestId('channel-member-more').click();
	await page.locator(`[data-action="${action}"]`).click();
}
async function addMember(name: string) {
	await page.getByTestId('channel-add-member').click();
	await page.getByTestId('channel-add-option').filter({ hasText: name }).click();
	await expect(member(name)).toHaveCount(1);
}
async function send(text: string) {
	await page.getByLabel('Message').fill(text);
	await page.getByLabel('Message').press('Enter');
}

test('create a channel from the sidebar', async () => {
	await expect(page.getByTestId('sidebar-channels')).toBeVisible();
	await page.getByTestId('new-channel-open').click();
	const dlg = page.getByRole('dialog', { name: 'New channel' });
	await dlg.getByLabel('Name').fill('Launch');
	const bot = (name: string) => dlg.getByTestId('new-channel-bot').filter({ hasText: name });
	await bot('Engineer').click();
	await bot('Researcher').click();
	await expect(bot('Engineer')).toContainText('Lead');
	await dlg.getByRole('button', { name: 'Create channel' }).click();

	await expect(page).toHaveURL(/\/chat\/channel\/[^/]+$/);
	await expect(page.getByTestId('channel-name')).toHaveText('Launch');
	await expect(page.getByTestId('channel-count')).toContainText('2 bots');
	await expect(page.getByTestId('channel-lead')).toContainText('Engineer');
	const row = page.getByTestId('channel-row').filter({ hasText: 'Launch' });
	await expect(row).toBeVisible();
	await expect(row).toHaveAttribute('data-selected', 'true');
	// a channel is not listed among the ordinary chats
	await expect(page.getByTestId('thread-row').filter({ hasText: 'Launch' })).toHaveCount(0);
});

test('rename the channel from its header', async () => {
	await page.getByTestId('channel-rename').click();
	const dlg = page.getByRole('dialog', { name: 'Rename channel' });
	await expect(dlg.getByLabel('Name')).toHaveValue('Launch');
	await dlg.getByLabel('Name').fill('Launch week');
	await dlg.getByRole('button', { name: 'Save' }).click();
	await expect(dlg).toHaveCount(0);
	await expect(page.getByTestId('channel-name')).toHaveText('Launch week');
	await expect(page.getByTestId('channel-row').filter({ hasText: 'Launch week' })).toBeVisible();
	// an empty name is refused in the dialog
	await page.getByTestId('channel-rename').click();
	await dlg.getByLabel('Name').fill('  ');
	await dlg.getByRole('button', { name: 'Save' }).click();
	await expect(dlg).toContainText('Give the channel a name');
	await dlg.getByRole('button', { name: 'Cancel' }).click();
	await expect(page.getByTestId('channel-name')).toHaveText('Launch week');
});

test('add and remove members, change the lead', async () => {
	await page.getByTestId('channel-members-toggle').click();
	await expect(page.getByTestId('channel-members')).toBeVisible();
	await expect(page.getByTestId('channel-member')).toHaveCount(2);

	await addMember('Writer');
	await expect(page.getByTestId('channel-member')).toHaveCount(3);
	await expect(line('joined')).toContainText('Writer');

	await memberAction('Researcher', 'remove');
	await expect(page.getByTestId('channel-member')).toHaveCount(2);
	await expect(line('left')).toContainText('Researcher');

	await memberAction('Writer', 'make-lead');
	await expect(member('Writer')).toHaveAttribute('data-lead', 'true');
	await expect(page.getByTestId('channel-lead')).toContainText('Writer');
	await expect(line('lead')).toContainText('Writer');
});

test('an @mention goes to that bot; no mention: the lead answers', async () => {
	// the composer offers the members after "@" and inserts the handle
	const box = page.getByLabel('Message');
	await box.fill('');
	await box.pressSequentially('@eng');
	const menu = page.getByTestId('mention-menu');
	await expect(menu).toBeVisible();
	await expect(menu.getByTestId('mention-option')).toHaveCount(1);
	await expect(menu.getByTestId('mention-option')).toContainText('Engineer');
	await box.press('Enter');
	await expect(menu).toHaveCount(0);
	await expect(box).toHaveValue('@eng ');
	await box.pressSequentially('how is the build?');
	await box.press('Enter');
	const eng = page.locator('[data-testid="channel-reply"][data-author-bot-id$="_eng"]');
	await expect(eng).toHaveCount(1, { timeout: 20_000 });
	await expect(eng.getByTestId('channel-reply-author')).toHaveText('Engineer');
	await expect(eng).toContainText('how is the build?');

	await send('What should we ship first?');
	const writer = page.locator('[data-testid="channel-reply"][data-author-bot-id$="_writer"]');
	await expect(writer).toHaveCount(1, { timeout: 20_000 });
	await expect(writer.getByTestId('channel-reply-author')).toHaveText('Writer');
	await expect(writer).toContainText('What should we ship first?');
	await expect(eng).toHaveCount(1);

	// two mentions: both answer
	await send('@eng and @writer please sync');
	await expect(eng).toHaveCount(2, { timeout: 20_000 });
	await expect(writer).toHaveCount(2, { timeout: 20_000 });
});

test('a channel holds at most 6 bots', async () => {
	for (const name of ['Researcher', 'Analyst', 'Designer', 'Ops']) await addMember(name);
	await expect(page.getByTestId('channel-member')).toHaveCount(6);
	await expect(page.getByTestId('channel-members-count')).toContainText('6 of 6');
	await expect(page.getByTestId('channel-add-member')).toBeDisabled();
	await expect(page.getByTestId('channel-cap-note')).toBeVisible();
	await expect(page.getByTestId('channel-count')).toContainText('6 bots');

	// the new-channel picker stops at 6 too
	await page.getByTestId('new-channel-open').click();
	const dlg = page.getByRole('dialog', { name: 'New channel' });
	const boxes = dlg.getByTestId('new-channel-bot');
	await expect(boxes).toHaveCount(7);
	for (let i = 0; i < 6; i++) await boxes.nth(i).click();
	await expect(dlg.getByTestId('new-channel-cap')).toContainText('6/6');
	await expect(boxes.nth(6).locator('input')).toBeDisabled();
	await dlg.getByRole('button', { name: 'Cancel' }).click();

	// the roster survives a reload
	await page.reload();
	await expect(page.getByTestId('channel-count')).toContainText('6 bots');
	await expect(page.getByTestId('channel-lead')).toContainText('Writer');
});
