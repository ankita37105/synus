import { test, expect, type Browser, type Page } from '@playwright/test';

const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64');

async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Filer');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('filer-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.goto('/settings/models');
	await page.getByLabel('Provider', { exact: true }).selectOption('openai');
	await page.getByLabel('Label').fill('Files OpenAI');
	await page.getByLabel('API key').fill('sk-files-E2E-1234');
	await page.getByRole('button', { name: 'Test key' }).click();
	await expect(page.getByTestId('key-test-ok')).toContainText('The key works');
	await page.getByLabel('Available models').selectOption('gpt-4.1-mini');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect(page.getByText('Key saved on Synus.')).toBeVisible();
	await page.goto('/chat/new');
	return { ctx, page };
}

test('image attachment: thumbnail in the message, lightbox with zoom, Escape, focus returns', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'img@example.com');
	await page.getByTestId('attach-input').setInputFiles({ name: 'photo.png', mimeType: 'image/png', buffer: PNG });
	await expect(page.getByTestId('attachment-chip')).toContainText('photo.png');
	await page.getByLabel('Message').fill('What is in this?');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);

	const att = page.getByTestId('message-attachment');
	const img = att.getByRole('img', { name: 'photo.png' });
	await expect(img).toBeVisible();
	await expect(img).toHaveJSProperty('complete', true);
	expect(await img.evaluate((e: HTMLImageElement) => e.src.startsWith('blob:'))).toBe(true);

	const opener = att.getByRole('button', { name: 'View photo.png' });
	await opener.click();
	const dlg = page.getByRole('dialog', { name: 'photo.png' });
	await expect(dlg).toBeVisible();
	await expect(dlg.getByTestId('lightbox-img')).toHaveAttribute('alt', 'photo.png');
	await expect(dlg.getByTestId('zoom-level')).toHaveText('100%');
	await dlg.getByRole('button', { name: 'Zoom in' }).click();
	await expect(dlg.getByTestId('zoom-level')).toHaveText('125%');
	await dlg.getByRole('button', { name: 'Zoom out' }).click();
	await dlg.getByRole('button', { name: 'Zoom out' }).click();
	await expect(dlg.getByTestId('zoom-level')).toHaveText('80%');
	await dlg.getByRole('button', { name: 'Reset zoom' }).click();
	await expect(dlg.getByTestId('zoom-level')).toHaveText('100%');

	await page.keyboard.press('Escape');
	await expect(dlg).toHaveCount(0);
	await expect(opener).toBeFocused();

	// the Close button works too
	await opener.click();
	await page.getByRole('dialog', { name: 'photo.png' }).getByRole('button', { name: 'Close', exact: true }).click();
	await expect(page.getByRole('dialog')).toHaveCount(0);
	await ctx.close();
});

// the chat shows one "N files" line; the cards are in the Files panel
async function filesDialog(page: Page) {
	await page.getByTestId('files-button').click();
	return page.getByRole('dialog', { name: 'Files in this chat' });
}

test('file cards: Slides label, agent-created image thumbnail with Open, PDF with Open', async ({ browser }) => {
	const { ctx, page } = await setup(browser, 'cards@example.com');
	await page.getByLabel('Message').fill('Make me a slide deck about our launch');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	await expect(page.getByTestId('file-cards').getByTestId('more-files')).toBeVisible({ timeout: 30_000 });
	await expect(page.getByTestId('file-cards').getByTestId('file-card')).toHaveCount(0);
	let dlg = await filesDialog(page);
	const pptx = dlg.getByTestId('file-card').filter({ hasText: 'deck.pptx' });
	await expect(pptx).toBeVisible({ timeout: 30_000 });
	await expect(pptx.getByTestId('file-kind')).toContainText('Slides');
	await expect(pptx.getByTestId('file-open')).toHaveCount(0); // only PDFs and images open in a tab
	await expect(pptx.getByTestId('file-download')).toBeVisible();
	await page.keyboard.press('Escape');

	// a message sent during a run joins that run: wait for it to finish to start a new task
	await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 30_000 });
	await page.getByLabel('Message').fill('Now draw a picture of a gradient');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page.getByTestId('file-cards').getByTestId('more-files')).toHaveCount(2, { timeout: 30_000 });
	dlg = await filesDialog(page);
	const pic = dlg.getByTestId('file-card').filter({ hasText: 'picture.png' });
	await expect(pic).toBeVisible({ timeout: 30_000 });
	const thumb = pic.getByRole('img', { name: 'picture.png' });
	await expect(thumb).toBeVisible();
	await expect(thumb).toHaveJSProperty('complete', true);
	const w = await thumb.evaluate((e: HTMLImageElement) => e.getBoundingClientRect().width);
	expect(w).toBeLessThanOrEqual(320);
	await expect(pic.getByTestId('file-kind')).toContainText('Image');
	const [tab] = await Promise.all([ctx.waitForEvent('page'), pic.getByRole('button', { name: /^Open picture\.png/ }).click()]);
	await tab.waitForLoadState();
	expect(tab.url().startsWith('blob:')).toBe(true);
	await tab.close();
	await page.keyboard.press('Escape');

	// a message sent during a run joins that run: wait for it to finish to start a new task
	await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 30_000 });
	await page.getByLabel('Message').fill('Write a pdf summary');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page.getByTestId('file-cards').getByTestId('more-files')).toHaveCount(3, { timeout: 30_000 });
	dlg = await filesDialog(page);
	const pdf = dlg.getByTestId('file-card').filter({ hasText: 'report.pdf' });
	await expect(pdf).toBeVisible({ timeout: 30_000 });
	await expect(pdf.getByTestId('file-kind')).toContainText('PDF');
	await expect(pdf.getByTestId('file-open')).toBeVisible();
	await expect(pdf.getByTestId('file-download')).toBeVisible();
	await ctx.close();
});
