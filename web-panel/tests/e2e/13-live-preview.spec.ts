import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

/** A fresh user with one OpenAI key stored on Synus (no server): runs go to Synus cloud. */
async function setup(browser: Browser, email: string, viewport = { width: 1280, height: 800 }) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Livey');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('livey-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.goto('/chat?settings=models');
	await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
	await page.getByLabel('Provider', { exact: true }).selectOption('openai');
	await page.getByLabel('Label').fill('Live OpenAI');
	await page.getByLabel('API key').fill('sk-live-E2E-1234');
	await page.getByRole('button', { name: 'Test key' }).click();
	await expect(page.getByTestId('key-test-ok')).toContainText('The key works');
	await page.getByLabel('Available models').selectOption('gpt-4.1-mini');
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
	return { ctx, page };
}

const picker = (page: Page) => page.getByRole('button', { name: /^Model:/ });

test('Auto model is pinned first, chosen by default, and the task shows which model it picked', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'auto-model@example.com');
	await expect(picker(page)).toHaveAccessibleName('Model: Auto model');
	await picker(page).click();
	const menu = page.getByRole('menu');
	const auto = menu.getByTestId('model-option-auto');
	await expect(auto).toContainText('Auto');
	await expect(auto).toContainText('Picks the best model for each agent');
	await expect(auto).toHaveAttribute('aria-checked', 'true');
	// pinned first: before every key group
	await expect(menu.getByRole('menuitemradio').first()).toHaveAttribute('data-model', 'auto');
	// the hub's virtual "auto" entry is not listed again as a normal model
	await expect(menu.getByTestId('model-option').filter({ hasText: /^auto/ })).toHaveCount(0);

	// pick a concrete model, then back to Auto
	await menu.locator('[data-testid=model-option][data-model="gpt-4.1-mini"]').first().click();
	await expect(picker(page)).toHaveAccessibleName('Model: gpt-4.1-mini');
	await picker(page).click();
	await expect(page.getByTestId('model-option-auto')).toHaveAttribute('aria-checked', 'false');
	await page.getByTestId('model-option-auto').click();
	await expect(picker(page)).toHaveAccessibleName('Model: Auto model');
	// searching hides the pinned row
	await picker(page).click();
	await page.getByTestId('model-search').fill('mini');
	await expect(page.getByTestId('model-option-auto')).toHaveCount(0);
	await page.keyboard.press('Escape');

	// the server chip keeps its own "Auto" label
	await expect(page.getByTestId('server-picker')).toContainText('Auto');

	// Auto runs (the mock, like the hub, only marks a task "auto" when model "auto" was sent): the
	// task header names the model the hub chose
	await page.getByLabel('Message').fill('hello');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	await expect(page.getByTestId('task-server')).toContainText('Synus cloud');
	await expect(page.getByTestId('task-model')).toHaveText(/Auto · gpt-4\.1-mini/);
	await ctx.close();
});

test('a message sent while the task runs joins it: Send next to Stop, Enter sends, the run answers it', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'send-running@example.com');
	await page.getByLabel('Message').fill('Research cloud pricing and write a Word report');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);

	// while it runs: Stop and Send side by side, a placeholder that says what happens
	const stop = page.getByRole('button', { name: 'Stop' });
	await expect(stop).toBeVisible();
	const send = page.getByRole('button', { name: 'Send' });
	await expect(send).toBeVisible();
	await expect(send).toBeDisabled(); // nothing typed yet
	const box = page.getByLabel('Message');
	await expect(box).toHaveAttribute('placeholder', /Add a message — .+ will pick it up/);

	await box.fill('Also add a section on egress costs');
	await expect(send).toBeEnabled();
	await box.press('Enter');
	await expect(box).toHaveValue('');
	await expect(page.getByRole('main').getByText('Also add a section on egress costs', { exact: true })).toBeVisible();
	// no second run: still one task timeline and the first one keeps running
	await expect(page.getByTestId('task')).toHaveCount(1);
	await expect(page.getByText(/Got your follow-up: "Also add a section on egress costs"/)).toBeVisible({ timeout: 30_000 });
	await expect(stop).toHaveCount(0, { timeout: 30_000 });
	await expect(page.getByTestId('task')).toHaveCount(1);
	// the Word file shows once, under the last reply
	await expect(page.getByTestId('file-card').filter({ hasText: 'report.docx' })).toHaveCount(1);
	await ctx.close();
});

test('a web page the agent makes opens in the preview panel: sandboxed frame, Code tab, mobile width, reopen from the card', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'preview@example.com');
	await page.getByLabel('Message').fill('Build a landing page for a bakery');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);

	// opens by itself while the run is live
	const panel = page.getByTestId('preview-panel');
	await expect(panel).toBeVisible({ timeout: 30_000 });
	await expect(panel.getByTestId('preview-name')).toHaveText('landing.html');
	const frame = panel.getByTestId('preview-frame');
	await expect(frame).toBeVisible();
	const sandbox = await frame.getAttribute('sandbox');
	expect(sandbox).toBe('allow-scripts');
	expect(sandbox).not.toContain('allow-same-origin');
	const srcdoc = (await frame.getAttribute('srcdoc')) ?? '';
	expect(srcdoc).toContain('http-equiv="Content-Security-Policy"');
	expect(srcdoc).toContain("connect-src 'none'");
	expect(srcdoc.indexOf('Content-Security-Policy')).toBeLessThan(srcdoc.indexOf('<style>'));

	// the page renders and its own script runs, but it cannot reach the app (opaque origin)
	const inner = page.frameLocator('[data-testid=preview-frame]');
	await expect(inner.locator('#title')).toContainText('Build a landing page for a bakery');
	await expect(inner.locator('body')).toHaveAttribute('data-ready', 'yes');
	await inner.locator('#cta').click();
	await expect(inner.locator('#cta')).toHaveText('Thanks!');
	const origin = await page.frames().find((f) => f !== page.mainFrame() && f.url() === 'about:srcdoc')?.evaluate(() => {
		try {
			return String(window.parent.document.title);
		} catch {
			return 'blocked';
		}
	});
	expect(origin).toBe('blocked');

	// desktop / mobile width
	await expect(frame).toHaveAttribute('data-width', 'desktop');
	await panel.getByTestId('preview-width-mobile').click();
	await expect(frame).toHaveAttribute('data-width', 'mobile');
	const w = await frame.evaluate((e) => e.getBoundingClientRect().width);
	expect(w).toBeLessThanOrEqual(391);
	await panel.getByTestId('preview-width-desktop').click();
	await expect(frame).toHaveAttribute('data-width', 'desktop');

	// Code tab shows the source
	await panel.getByTestId('preview-tab-code').click();
	await expect(panel.getByTestId('preview-code')).toContainText('<!doctype html>');
	await panel.getByTestId('preview-tab-preview').click();
	await expect(frame).toBeVisible();

	// close, then reopen from the file card's Preview pill
	await panel.getByTestId('preview-close').click();
	await expect(panel).toHaveCount(0);
	const card = page.getByTestId('file-card').filter({ hasText: 'landing.html' });
	await expect(card).toBeVisible();
	await card.getByTestId('file-preview').click();
	await expect(page.getByTestId('preview-panel')).toBeVisible();
	await expect(page.getByTestId('preview-frame')).toHaveAttribute('sandbox', 'allow-scripts');
	await page.keyboard.press('Escape');
	await expect(page.getByTestId('preview-panel')).toHaveCount(0);

	// the Files dialog has the Preview pill too and closes itself when it opens the panel
	await page.getByTestId('files-button').click();
	const dlg = page.getByRole('dialog', { name: 'Files in this chat' });
	await dlg.getByTestId('file-card').filter({ hasText: 'landing.html' }).getByTestId('file-preview').click();
	await expect(dlg).toHaveCount(0);
	await expect(page.getByTestId('preview-panel')).toBeVisible();
	await ctx.close();
});

test('on a phone the preview is a full-screen sheet', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'preview-phone@example.com', { width: 390, height: 800 });
	await page.getByLabel('Message').fill('Make a simple web page about tea');
	await page.getByRole('button', { name: 'Send' }).click();
	const panel = page.getByTestId('preview-panel');
	await expect(panel).toBeVisible({ timeout: 30_000 });
	const box = await panel.boundingBox();
	expect(box).not.toBeNull();
	expect(Math.round(box!.width)).toBe(390);
	expect(Math.round(box!.height)).toBe(800);
	await expect(page.getByTestId('preview-frame')).toHaveAttribute('sandbox', 'allow-scripts');
	await panel.getByTestId('preview-close').click();
	await expect(panel).toHaveCount(0);
	await ctx.close();
});
