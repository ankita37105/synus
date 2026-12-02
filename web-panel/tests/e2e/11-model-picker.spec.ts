import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

/** A fresh user with one key stored on Synus that lists 200 models (the mock does this for "many-models"). */
async function setup(browser: Browser, email: string, viewport = { width: 1280, height: 800 }) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Picker');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('picker-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await page.getByLabel('Provider', { exact: true }).selectOption('openrouter');
	await page.getByLabel('Label').fill('Gateway');
	await page.getByLabel('API key').fill('sk-many-models-1234');
	await page.getByRole('button', { name: 'Test key' }).click();
	await expect(page.getByTestId('key-test-ok')).toContainText('The key works');
	await expect(page.getByLabel('Available models').locator('option')).toHaveCount(200);
	await page.getByLabel('Available models').selectOption('vendor-0/model-001');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.')).toBeVisible();
	await page.getByTestId('settings-close').click(); // the overlay is modal: close it before navigating
	// client-side navigation: the mock keeps the key's model list in memory only
	// phones have no sidebar on a bot's chat (it is a full screen): use the new-chat shortcut there
	const newChat = page.getByRole('link', { name: 'New chat' }).filter({ visible: true });
	if (await newChat.count()) await newChat.first().click();
	else {
		await expect(page.locator('[aria-modal="true"]')).toHaveCount(0); // Settings has finished closing
		await page.keyboard.press('Alt+n'); // new chat with the bot on screen (browsers keep Ctrl+N for themselves; Ctrl+K is the palette)
		await expect(page).toHaveURL(/\/b\/[^/]+\/new$/); // wait for the new page before typing
	}
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await openComposerOptions(page);
	await expect(picker(page)).toBeVisible();
	return { ctx, page };
}

const picker = (page: Page) => page.getByRole('button', { name: /^Model:/ });

async function insideViewport(page: Page) {
	const box = await page.getByRole('menu').boundingBox();
	const vp = page.viewportSize()!;
	expect(box).not.toBeNull();
	expect(box!.x).toBeGreaterThanOrEqual(0);
	expect(box!.y).toBeGreaterThanOrEqual(0);
	expect(box!.x + box!.width).toBeLessThanOrEqual(vp.width + 0.5);
	expect(box!.y + box!.height).toBeLessThanOrEqual(vp.height + 0.5);
	return box!;
}

test('200 models: the menu scrolls, the last one can be selected, "Manage model keys" stays pinned', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'picker1@example.com');
	await picker(page).click();
	const menu = page.getByRole('menu');
	await expect(menu).toBeVisible();
	await expect(page.getByTestId('model-search')).toBeFocused();
	await expect(page.getByTestId('model-option')).toHaveCount(200);
	const box = await insideViewport(page);
	expect(box.height).toBeLessThanOrEqual(420.5);

	const body = menu.locator('[data-menu-body]');
	expect(await body.evaluate((el) => el.scrollHeight > el.clientHeight + 50)).toBe(true);
	await body.evaluate((el) => (el.scrollTop = el.scrollHeight));
	const last = menu.locator('[data-model="vendor-7/model-200"]');
	await expect(last).toBeInViewport();
	await expect(menu.getByRole('link', { name: 'Manage model keys' })).toBeInViewport();
	await last.click();
	await expect(menu).toHaveCount(0);
	await expect(picker(page)).toHaveAccessibleName('Model: vendor-7/model-200');

	// the pick is remembered: "Recent" is on top the next time
	await picker(page).click();
	const first = menu.locator('[role="group"]').first();
	await expect(first.getByText('Recent', { exact: true })).toBeVisible();
	await expect(first.getByRole('menuitemradio').first()).toHaveAttribute('data-model', 'vendor-7/model-200');
	await expect(first.getByRole('menuitemradio').first()).toHaveAttribute('aria-checked', 'true');
	await ctx.close();
});

test('search narrows the list and the keyboard keeps working', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'picker2@example.com');
	await picker(page).click();
	const search = page.getByTestId('model-search');
	await expect(search).toBeFocused();
	await search.fill('model-15');
	await expect(page.getByTestId('model-option')).toHaveCount(10); // 150..159
	await search.fill('gateway openrouter vendor-3');
	await expect(page.getByTestId('model-option')).toHaveCount(25);
	await search.fill('zzzz-nothing');
	await expect(page.getByText('No models match your search.')).toBeVisible();
	await expect(page.getByRole('link', { name: 'Manage model keys' })).toBeVisible();

	await search.fill('model-120');
	await expect(page.getByTestId('model-option')).toHaveCount(1);
	await page.keyboard.press('ArrowDown');
	await expect(page.getByTestId('model-option').first()).toBeFocused();
	await page.keyboard.press('Home'); // on an item: still roving focus
	await expect(page.getByTestId('model-option').first()).toBeFocused();
	await page.keyboard.press('Escape');
	await expect(page.getByRole('menu')).toHaveCount(0);
	await expect(picker(page)).toBeFocused();

	// reopening starts with an empty search; Enter in the search box picks the first match
	await picker(page).click();
	await expect(page.getByTestId('model-search')).toHaveValue('');
	await page.getByTestId('model-search').fill('model-077');
	await page.keyboard.press('Enter');
	await expect(page.getByRole('menu')).toHaveCount(0);
	await expect(picker(page)).toHaveAccessibleName('Model: vendor-4/model-077');
	await ctx.close();
});

test('at 390px the menu stays inside the viewport, also on a short screen', async ({ browser }) => {
	for (const height of [800, 460]) {
		const { ctx, page } = await setup(browser, `picker-m${height}@example.com`, { width: 390, height });
		for (const open of [() => picker(page).click(), () => page.getByTestId('server-picker').click(), () => page.getByTestId('project-picker').click()]) {
			await open();
			await expect(page.getByRole('menu')).toBeVisible();
			await page.waitForTimeout(250); // the open animation
			await insideViewport(page);
			await page.keyboard.press('Escape');
			await expect(page.getByRole('menu')).toHaveCount(0);
		}
		await picker(page).click();
		await page.getByTestId('model-option').last().scrollIntoViewIfNeeded();
		await expect(page.getByTestId('model-option').last()).toBeInViewport();
		await insideViewport(page);
		await ctx.close();
	}
});
