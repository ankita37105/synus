import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

/** A fresh user. The mock treats a key containing "limited" as rate limited and "bad" as rejected. */
async function signup(browser: Browser, email: string, viewport = { width: 1280, height: 900 }) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Pooly');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('pooly-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	return { ctx, page };
}

async function addKey(page: Page, provider: string, label: string, value: string) {
	await page.getByLabel('Provider', { exact: true }).selectOption(provider);
	await page.getByLabel('Label', { exact: true }).fill(label);
	await page.getByLabel('API key').fill(value);
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.').last()).toBeVisible();
	await expect(page.locator('li', { hasText: label })).toHaveCount(1);
}

const editor = (page: Page) => page.getByRole('dialog', { name: 'New load-balancing group' });

test('providers are grouped, a group is created, tested, shows health, joins the picker and is deleted', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'pools1@example.com');
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first

	// empty state: one call to action, none until a key exists
	await expect(page.getByTestId('pools-empty')).toContainText('Add a provider key above');
	await expect(page.getByTestId('add-pool')).toHaveCount(0);

	await addKey(page, 'anthropic', 'Primary', 'sk-primary-1234');
	await addKey(page, 'openai', 'Spare OpenAI', 'sk-limited-5678');
	await expect(page.getByTestId('provider-group')).toHaveText(['OpenAI', 'Anthropic']);
	await expect(page.locator('li', { hasText: 'Primary' }).getByTestId('storage-where')).toHaveText('On Synus');

	await expect(page.getByTestId('pools-empty')).toContainText('Put two or more keys');
	await expect(page.getByText('Group keys from several providers under one name.').first()).toBeVisible();
	await page.getByTestId('add-pool').click();
	await expect(editor(page)).toBeVisible();

	// alias validation
	const save = editor(page).getByRole('button', { name: 'Create group' });
	await editor(page).getByLabel('Name', { exact: true }).fill('auto');
	await expect(editor(page).getByText('taken by the built-in Auto model')).toBeVisible();
	await editor(page).getByLabel('Name', { exact: true }).fill('my pool');
	await expect(editor(page).getByText('lowercase letters, numbers, dots, dashes')).toBeVisible();
	await save.click();
	await expect(editor(page)).toBeVisible(); // nothing was sent
	await editor(page).getByLabel('Name', { exact: true }).fill('smart');
	await expect(editor(page).getByText('lowercase letters, numbers, dots, dashes')).toHaveCount(0);

	// two members; weight appears only for "Spread by weight"
	await editor(page).getByRole('button', { name: 'Add a key' }).click();
	await expect(editor(page).getByTestId('member-row')).toHaveCount(2);
	await expect(editor(page).getByLabel('Weight')).toHaveCount(0);
	await editor(page).getByLabel('How to share requests').selectOption('weighted');
	await expect(editor(page).getByLabel('Weight')).toHaveCount(2);
	await editor(page).getByLabel('How to share requests').selectOption('priority');
	await expect(editor(page).getByRole('button', { name: 'Move up' }).first()).toBeDisabled();

	// advanced is collapsed
	await expect(editor(page).getByLabel('Pause time (seconds)')).toBeHidden();
	await editor(page).getByText('Advanced', { exact: true }).click();
	await expect(editor(page).getByLabel('Pause time (seconds)')).toBeVisible();
	await save.click();
	await expect(editor(page)).toHaveCount(0);

	// the card: plain strategy words, both keys, live health
	const card = page.getByTestId('pool-card').filter({ hasText: 'smart' });
	await expect(card).toHaveCount(1);
	await expect(card).toContainText('Try in order');
	await expect(card.getByTestId('pool-member')).toHaveCount(2);
	const states = card.getByTestId('member-health');
	await expect(states.filter({ hasText: 'Working' })).toHaveCount(1);
	await expect(states.filter({ hasText: 'Cooling down' })).toHaveCount(1);
	await expect(states.filter({ hasText: /back in \d+s/ })).toHaveCount(1);
	// the key list shows which group a key is in
	await expect(page.locator('li', { hasText: 'Primary' }).getByTestId('key-pools')).toHaveText('In group: smart');

	// Test: per-member latency, the limited key reports why
	await card.getByRole('button', { name: 'Test' }).click();
	await expect(card.getByTestId('pool-test-summary')).toContainText('1 of 2 answered');
	await expect(card.getByTestId('member-latency')).toHaveCount(1);
	await expect(card.getByTestId('member-latency')).toContainText(/\d+ ms/);
	await expect(card.getByTestId('member-error')).toContainText('Rate limited');

	// the composer picker lists the group under "Load-balanced" with a pool badge
	await page.getByTestId('settings-close').click();
	await page.getByRole('link', { name: 'New chat' }).first().click();
	await openComposerOptions(page);
	await page.getByRole('button', { name: /^Model:/ }).click();
	const menu = page.getByRole('menu');
	await expect(menu.getByText('Load-balanced')).toBeVisible();
	const opt = menu.locator('[data-testid="model-option"][data-model="smart"]').last();
	await expect(opt.getByTestId('pool-badge')).toHaveText('pool');
	await opt.click();
	await expect(page.getByRole('button', { name: /^Model:/ })).toHaveAccessibleName('Model: smart');

	// it also appears as the chosen default in Settings
	// client-side only: the mock keeps pools and key values in memory, a reload would drop them
	await page.getByTestId('settings-open').click();
	await page.getByTestId('settings-nav-models').click();
	await expect(page.getByLabel('Model for new chats')).toHaveValue('::smart');

	// edit: change the strategy, then delete
	await page.getByTestId('pool-card').getByRole('button', { name: 'Edit' }).click();
	await page.getByRole('dialog', { name: 'Edit smart' }).getByLabel('How to share requests').selectOption('latency');
	await page.getByRole('dialog', { name: 'Edit smart' }).getByRole('button', { name: 'Save group' }).click();
	await expect(page.getByTestId('pool-card')).toContainText('Fastest');

	await page.getByRole('button', { name: 'Delete group smart' }).click();
	await page.getByRole('dialog').last().getByRole('button', { name: 'Delete group' }).click();
	await expect(page.getByTestId('pool-card')).toHaveCount(0);
	await expect(page.getByTestId('pools-empty')).toBeVisible();
	await expect(page.locator('li', { hasText: 'Primary' })).toHaveCount(1); // the keys stay

	await page.getByTestId('settings-close').click();
	await openComposerOptions(page);
	await page.getByRole('button', { name: /^Model:/ }).click();
	await expect(page.locator('[data-testid="model-option"][data-model="smart"]')).toHaveCount(0);
	await ctx.close();
});

test('a rejected key shows a warning on the key and "Key rejected" in the group', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'pools2@example.com');
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await addKey(page, 'anthropic', 'Good', 'sk-good-1234');
	await addKey(page, 'openai', 'Broken', 'sk-bad-5678');
	await page.getByTestId('add-pool').click();
	await editor(page).getByLabel('Name', { exact: true }).fill('mix');
	await editor(page).getByRole('button', { name: 'Add a key' }).click();
	await editor(page).getByRole('button', { name: 'Create group' }).click();
	const card = page.getByTestId('pool-card');
	await expect(card.getByTestId('member-health').filter({ hasText: 'Key rejected' })).toHaveCount(1);
	await expect(page.locator('li', { hasText: 'Broken' }).getByTestId('key-auth-failed')).toBeVisible();
	await expect(page.locator('li', { hasText: 'Good' }).getByTestId('key-auth-failed')).toHaveCount(0);
	await ctx.close();
});

test('at 390px the group editor fits the screen', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'pools3@example.com', { width: 390, height: 780 });
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await addKey(page, 'anthropic', 'Phone key', 'sk-phone-1234');
	await page.getByTestId('add-pool').click();
	const dlg = editor(page);
	await expect(dlg).toBeVisible();
	await page.waitForTimeout(250);
	const box = await dlg.boundingBox();
	expect(box!.x).toBeGreaterThanOrEqual(-0.5);
	expect(box!.x + box!.width).toBeLessThanOrEqual(390.5);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= 391)).toBe(true);
	await expect(dlg.getByRole('button', { name: 'Create group' })).toBeInViewport();
	await ctx.close();
});
