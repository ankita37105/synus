import { test, expect, type Browser } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { expectNoSecretsInStorage, openComposerOptions } from './helpers';

const CLOUD_KEY = 'sk-cloud-E2E-SECRET-91ac4d7e';

/** A fresh browser context with a newly signed-up user and NO server. */
async function signup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Cloudy');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('cloudy-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	return { ctx, page };
}

test('no server: add a key that lives on Synus, chat, search, get a Word file to download', async ({ browser }) => {
	test.setTimeout(180_000); // the files now open from the Files dialog: more steps
	const { ctx, page } = await signup(browser, 'cloud@example.com');

	// nothing is set up yet: a plain hint, no demand for a server
	await expect(page.getByText('Add a model key to start. No server needed.')).toBeVisible();
	const checklist = page.getByTestId('setup-checklist');
	await expect(checklist.getByRole('link', { name: /Connect a server/ })).toContainText('optional');

	// ---- Settings > Models: "Use on Synus" is the default and the only choice without a server ----
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await expect(page.getByRole('radio', { name: /Use on Synus/ })).toBeChecked();
	await expect(page.getByRole('radio', { name: /Locked to my server/ })).toBeDisabled();
	await expect(page.getByText('Stored encrypted on Synus so it can run your requests.')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Encrypt and save key' })).toHaveCount(0);

	// provider choices and the API style default to the provider
	const provider = page.getByLabel('Provider', { exact: true });
	for (const p of ['OpenAI', 'Anthropic', 'OpenRouter', 'Google', 'xAI', 'Groq', 'DeepSeek', 'Mistral', 'Together', 'Fireworks', 'Ollama', 'Custom (OpenAI-compatible)'])
		await expect(provider.getByRole('option', { name: p, exact: true })).toHaveCount(1);
	await expect(page.getByLabel('API style')).toHaveValue('anthropic_messages');
	await provider.selectOption('openai');
	await expect(page.getByLabel('API style')).toHaveValue('openai_chat');
	await page.getByLabel('API style').selectOption('openai_responses');
	await expect(page.getByLabel('API style')).toHaveValue('openai_responses');

	// a refused key: the test fails, nothing stays stored
	await page.getByLabel('API key').fill('bad-key-0000');
	await page.getByRole('button', { name: 'Test key' }).click();
	await expect(page.getByRole('alert')).toContainText('rejected this key');
	await expect(page.getByLabel('API key')).toHaveValue('');
	await expect(page.locator('li', { hasText: 'OpenAI' })).toHaveCount(0);

	// a working key: test it, pick a model from the list, save
	await page.getByLabel('Label').fill('My OpenAI');
	await page.getByLabel('API key').fill(CLOUD_KEY);
	await page.getByRole('button', { name: 'Test key' }).click();
	await expect(page.getByTestId('key-test-ok')).toContainText('The key works');
	await expect(page.getByLabel('API key')).toHaveValue(''); // cleared once sent
	const models = page.getByLabel('Available models');
	await expect(models.locator('option')).toHaveCount(3);
	await models.selectOption('gpt-4.1-mini');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.')).toBeVisible();
	await expect(page.getByLabel('API key')).toHaveValue('');

	const row = page.locator('li', { hasText: 'My OpenAI' });
	await expect(row).toHaveCount(1); // the test did not leave a second copy
	await expect(row).toContainText('openai · gpt-4.1-mini');
	await expect(row.getByTestId('storage-badge')).toHaveText('Synus');
	await expect(page.locator('body')).not.toContainText(CLOUD_KEY);
	await expectNoSecretsInStorage(page, [CLOUD_KEY, 'bad-key-0000']);

	// the key alone completes the setup (the server stays optional)
	await expect(page.getByTestId('setup-checklist').locator('a[data-done="true"]').first()).toBeVisible();

	// ---- chat: the composer offers the model and "Synus cloud" ----
	await page.goto('/chat/new');
	await expect(page.getByText('Add a model key to start')).toHaveCount(0);
	// "Auto model" is the default; the key's model is offered in the picker
	await openComposerOptions(page);
	const modelPicker = page.getByRole('button', { name: /^Model:/ });
	await expect(modelPicker).toHaveAccessibleName('Model: Auto model');
	await modelPicker.click();
	await expect(page.getByRole('menuitemradio', { name: /gpt-4\.1-mini/ })).toBeVisible();
	await expect(page.getByTestId('model-search')).toBeFocused();
	await page.keyboard.press('Escape');
	await expect(page.getByRole('menu')).toHaveCount(0);
	await page.getByTestId('server-picker').click();
	await expect(page.getByRole('menuitemradio', { name: /Synus cloud/ })).toBeVisible();
	await expect(page.getByRole('menuitemradio', { name: /Auto \(best available\)/ })).toHaveAttribute('aria-checked', 'true');
	await page.keyboard.press('Escape');

	// attach a file: shows a chip with its size
	await page.getByTestId('attach-input').setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('my notes for the report') });
	const chip = page.getByTestId('attachment-chip');
	await expect(chip).toContainText('notes.txt');
	await expect(chip).toContainText('23 B');

	await page.getByLabel('Message').fill('Research cloud pricing and write a Word report');
	await page.getByRole('button', { name: 'Send' }).click(); // Auto, no server: runs on Synus cloud
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	await expect(page.getByTestId('message-attachment')).toContainText('notes.txt');
	await expect(page.getByRole('main').getByText('[Attached file:')).toHaveCount(0);

	// the task ran on Synus cloud and finished
	await expect(page.getByTestId('task-server')).toContainText('Synus cloud');
	// the chat shows one compact line; the files themselves live in the Files panel
	const pill = page.getByTestId('file-cards').getByTestId('more-files');
	await expect(pill).toBeVisible({ timeout: 30_000 });
	await expect(pill).toContainText(/\d+ files? · open Files/);
	await expect(page.getByTestId('file-cards').getByTestId('file-card')).toHaveCount(0);
	await pill.click();
	const card = page.getByRole('dialog', { name: 'Files in this chat' }).getByTestId('file-card').filter({ hasText: 'report.docx' });
	await expect(card).toBeVisible();
	await expect(card).toContainText('Word · ');
	await page.keyboard.press('Escape');
	await expect(page.getByRole('dialog', { name: 'Files in this chat' })).toHaveCount(0);
	await expect(page.getByText('Done, this ran on Synus cloud.')).toBeVisible();
	await expect(page.getByRole('button', { name: /Thought for/ })).toBeVisible();

	// steps for tools read nicely
	await page.getByRole('button', { name: /Thought for/ }).click();
	const search = page.locator('[data-testid=step][data-tool=web_search]');
	await expect(search).toContainText('Searched');
	await expect(search.getByTestId('step-sub')).toContainText('Research cloud pricing and write a Word report');
	await expect(page.locator('[data-testid=step][data-tool=fetch_url]').getByTestId('step-sub')).toHaveText('example.com/pricing-guide');
	await expect(page.locator('[data-testid=step][data-tool=create_file]').getByTestId('step-sub')).toHaveText('report.docx');

	// the file card (in the Files dialog) downloads
	await pill.click();
	await expect(card).toBeVisible();
	const dl = card.getByRole('link', { name: 'Download report.docx' });
	await expect(dl).toHaveAttribute('href', /^\/api\/files\/[^/]+\/download$/);
	const [download] = await Promise.all([page.waitForEvent('download'), dl.click()]);
	expect(download.suggestedFilename()).toBe('report.docx');
	const body = readFileSync((await download.path())!, 'utf8');
	expect(body).toContain('Mock document generated by Synus cloud');
	expect(body).toContain('Research cloud pricing');
	await page.keyboard.press('Escape');

	// ---- Files panel: uploads and creations, download and delete ----
	await expect(page.getByTestId('files-count')).toHaveText('2');
	await page.getByTestId('files-button').click();
	const dlg = page.getByRole('dialog', { name: 'Files in this chat' });
	const items = dlg.getByTestId('file-card');
	await expect(items).toHaveCount(2);
	await expect(items.filter({ hasText: 'notes.txt' })).toBeVisible();
	await expect(items.filter({ hasText: 'report.docx' }).getByRole('link', { name: /Download/ })).toBeVisible();
	await items.filter({ hasText: 'notes.txt' }).getByRole('button', { name: 'Delete notes.txt' }).click();
	await page.getByRole('dialog', { name: /Delete notes.txt/ }).getByRole('button', { name: 'Delete' }).click();
	await expect(items).toHaveCount(1);
	await page.keyboard.press('Escape');
	await expect(page.getByTestId('files-count')).toHaveText('1');

	// survives a reload: the card and the count come back from the hub
	await page.reload();
	await expect(page.getByTestId('file-cards').getByTestId('more-files')).toBeVisible();
	await expect(page.getByTestId('files-count')).toHaveText('1');

	// ---- explicit "Synus cloud" in the server picker; a plain chat makes no file ----
	await openComposerOptions(page);
	await page.getByTestId('server-picker').click();
	await page.getByTestId('server-option-cloud').click();
	await expect(page.getByTestId('server-picker')).toHaveAttribute('aria-label', 'Server: Synus cloud');
	await page.getByLabel('Message').fill('hello');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page.getByText('Here is a short answer to: hello')).toBeVisible({ timeout: 30_000 });
	await expect(page.getByTestId('file-cards')).toHaveCount(1);

	// delete the key: the copy says it is removed from Synus; nothing is left to run on
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await page.locator('li', { hasText: 'My OpenAI' }).getByRole('button', { name: 'Delete My OpenAI' }).click();
	await page.getByRole('dialog').last().getByRole('button', { name: 'Delete' }).click();
	await expect(page.getByText('My OpenAI deleted from Synus.')).toBeVisible();
	await expect(page.locator('li', { hasText: 'My OpenAI' })).toHaveCount(0);
	await ctx.close();
});

test('an invalid base URL is refused for a custom Synus key, and a key cannot be saved empty', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'cloud2@example.com');
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByRole('alert')).toContainText('Paste your API key');
	await page.getByLabel('Provider', { exact: true }).selectOption('custom');
	await page.getByLabel('API key').fill('sk-custom-never-kept');
	await page.getByRole('textbox', { name: 'Default model' }).fill('local-model');
	await page.getByLabel('Base URL').fill('http://llm.example.com/v1');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByRole('alert')).toContainText('must use https');
	await page.getByLabel('Base URL').fill('https://llm.example.com/v1');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.')).toBeVisible();
	await expect(page.locator('li', { hasText: 'Custom (OpenAI-compatible)' }).getByTestId('storage-badge')).toHaveText('Synus');
	await ctx.close();
});

test('with an unverified server: Synus keys still work and both kinds of key are labelled and offered', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'cloud3@example.com');
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await page.evaluate(() => (window as unknown as { __synusMock: { fastOnboard(): Promise<void> } }).__synusMock.fastOnboard());
	// the seeded server is not verified (pinned) yet, so it cannot receive sealed keys: the Synus choice is the only one
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await expect(page.getByRole('radio', { name: /Use on Synus/ })).toBeChecked();
	await page.getByLabel('API key').fill('sk-with-server-1234');
	await page.getByRole('textbox', { name: 'Default model' }).fill('gpt-4.1');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.')).toBeVisible();
	await expect(page.locator('li', { hasText: 'Seeded' }).getByTestId('storage-badge')).toHaveText('Server');
	await expect(page.locator('li', { hasText: 'Anthropic' }).getByTestId('storage-badge')).toHaveText('Synus');
	// the composer offers both kinds of key
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await page.getByRole('button', { name: /^Model:/ }).click();
	// one group per key: the server's key says where it lives, the Synus key is named after its provider
	const menu = page.getByRole('menu');
	await expect(menu.getByRole('group', { name: /Your server key/ })).toBeVisible();
	await expect(menu.getByRole('group').filter({ hasNotText: 'Your server key' }).filter({ hasText: 'Anthropic' }).first()).toBeVisible();
	await ctx.close();
});
