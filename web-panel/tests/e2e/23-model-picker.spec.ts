import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

// The composer's model picker: "Auto model" on a server chat, and keys grouped by who serves them.

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function signup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Pick');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('pick-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	return { ctx, page };
}

const picker = (page: Page) => page.getByRole('button', { name: /^Model:/ });

test('Auto model is offered on a server chat, both before and after the chat is pinned to the server', async ({ browser }) => {
	test.setTimeout(120_000);
	const { ctx, page } = await signup(browser, 'picker-auto@example.com');
	await mock(page, (m) => m.fastOnboard()); // "Fast VPS" with a key stored on it
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await expect(page.getByTestId('server-picker')).toContainText('Auto');

	// new chat, server "Auto": the Auto row sits on top of the menu
	await picker(page).click();
	await expect(page.getByRole('menu')).toBeVisible();
	await expect(page.getByTestId('model-option-auto')).toBeVisible();
	await expect(page.getByTestId('model-option-auto')).toContainText('Picks the best model');
	await page.keyboard.press('Escape');
	await expect(page.getByRole('menu')).toHaveCount(0);

	// an existing chat on that server: the server chip is locked, and Auto is still there
	await page.getByLabel('Message').fill('Summarise the disk usage on my server');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	await expect(page.getByTestId('server-picker')).toHaveAttribute('data-locked', 'true');
	await expect(page.getByTestId('server-picker')).toContainText('Fast VPS');
	await openComposerOptions(page);
	await picker(page).click();
	const auto = page.getByTestId('model-option-auto');
	await expect(auto).toBeVisible();
	await expect(auto).toContainText('on this server'); // "Picks the best model for each task, on this server"

	// choosing it names the picker "Auto model" and ticks the row
	await auto.click();
	await expect(page.getByRole('menu')).toHaveCount(0);
	await expect(picker(page)).toHaveAccessibleName('Model: Auto model');
	await picker(page).click();
	await expect(page.getByTestId('model-option-auto')).toHaveAttribute('aria-checked', 'true');

	// a search hides the Auto row (it is not a model name)
	await page.getByTestId('model-search').fill('gpt');
	await expect(page.getByTestId('model-option-auto')).toHaveCount(0);
	await ctx.close();
});

// NOT BUILT YET when this spec was written: the picker naming groups after who serves a key (from the
// key's label / base URL, src/lib/util/providers.ts) instead of the provider kind. Until that lands
// this test is expected to fail on the "Custom (OpenAI-compatible)" check.
test('model picker: groups are named after the provider, never "Custom (OpenAI-compatible)"', async ({ browser }) => {
	test.setTimeout(120_000);
	const { ctx, page } = await signup(browser, 'picker-groups@example.com');
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first

	// two keys of the "Custom (OpenAI-compatible)" kind that really are gateways, stored on Synus
	const addCustom = async (label: string, baseUrl: string, model: string) => {
		await page.getByLabel('Provider', { exact: true }).selectOption('custom');
		await page.getByLabel('Label', { exact: true }).fill(label);
		await page.getByLabel('Base URL').fill(baseUrl);
		await page.getByRole('textbox', { name: 'Default model' }).fill(model);
		await page.getByLabel('API key').fill(`sk-${label.toLowerCase()}-1234`);
		await page.getByRole('button', { name: 'Save key' }).click();
		await expect(page.getByText('Key saved on Synus.').last()).toBeVisible();
		await expect(page.locator('li', { hasText: label })).toHaveCount(1);
	};
	await addCustom('APIClaw', 'https://api.apiclaw.biz/v1', 'qwen-max');
	await addCustom('OpenRouter', 'https://openrouter.ai/api/v1', 'vendor/model-a');

	// client-side navigation: the mock keeps hub keys and their model lists in memory only
	await page.getByTestId('settings-close').click();
	await page.getByRole('link', { name: 'New chat' }).first().click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await openComposerOptions(page);
	await picker(page).click();
	const menu = page.getByRole('menu');
	await expect(menu).toBeVisible();

	await expect(menu.getByRole('group', { name: 'APIClaw' })).toBeVisible();
	await expect(menu.getByRole('group', { name: 'OpenRouter' })).toBeVisible();
	await expect(menu.getByRole('group', { name: 'APIClaw' }).locator('[data-model="qwen-max"]')).toHaveCount(1);
	await expect(menu.getByText('Custom (OpenAI-compatible)')).toHaveCount(0);
	// no row says it either (the second line is "<key label> · Synus")
	await expect(menu.getByTestId('model-option').filter({ hasText: 'Custom (OpenAI-compatible)' })).toHaveCount(0);
	await ctx.close();
});
