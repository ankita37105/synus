import { test, expect, type BrowserContext, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

// The SEO demo (a prompt with the word "seo" makes the mock spawn ten helpers) end to end:
// the transcript keeps file cards short, a helper opens findings-first (Result, Files, Activity
// folded), nothing ticks, and a finished helper can be messaged: that starts a "Follow-up ·" task.
//
// One run is shared by all tests (serial): the demo takes about a minute. Bypass is on for the chat
// so the "Submit sitemap to Search Console?" approval is granted automatically.

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

test.describe.configure({ mode: 'serial' });

let ctx: BrowserContext;
let page: Page;

const detail = () => page.getByTestId('agent-detail');
const FIRST_HELPER = 'Crawl & site map'; // first helper of the demo; writes seo/crawl.csv and seo/sitemap.xml

test.beforeAll(async ({ browser }) => {
	test.setTimeout(240_000);
	ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Helen');
	await page.getByLabel('Email').fill('helpers-seo@example.com');
	await page.getByLabel('Password').fill('helen-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await expect(page.getByTestId('server-picker')).toContainText('Auto');

	// Bypass on (confirm once), then ask for the SEO work
	await page.getByTestId('bypass-toggle').click();
	await page.getByTestId('bypass-confirm-yes').click();
	await expect(page.getByTestId('bypass-toggle')).toHaveAttribute('aria-pressed', 'true');
	await page.getByLabel('Message').fill('Do the SEO for abc.com');
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);

	// helpers appear, then the whole run ends
	await expect(page.getByTestId('task-agents').getByTestId('agent-pill').first()).toBeVisible({ timeout: 60_000 });
	await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 150_000 });
	await expect(page.getByTestId('more-files')).toBeVisible({ timeout: 30_000 });
});

test.afterAll(async () => {
	await ctx?.close();
});

test('the transcript shows at most 3 file cards, then "+N more files"', async () => {
	const stack = page.getByTestId('file-cards').last();
	await expect(stack).toBeVisible();
	const cards = stack.getByTestId('file-card');
	expect(await cards.count()).toBeGreaterThan(0);
	expect(await cards.count()).toBeLessThanOrEqual(3);
	await expect(stack.getByTestId('more-files')).toHaveText(/^\+\d+ more files/);
	const more = Number(/^\+(\d+)/.exec((await stack.getByTestId('more-files').textContent()) ?? '')?.[1]);
	expect(more).toBeGreaterThanOrEqual(1);
	// the rest sit behind the Files panel, which lists every file
	await stack.getByTestId('more-files').click();
	await expect(page.getByTestId('files-list')).toBeVisible();
	const shown = await cards.count();
	await expect.poll(() => page.getByTestId('files-list').getByTestId('file-card').count()).toBeGreaterThan(shown);
	await page.keyboard.press('Escape');
});

test('a helper opens findings-first: Result, Files with Download, Activity collapsed', async () => {
	await page.getByTestId('task-agents').getByTestId('agent-pill').first().click();
	await expect(page.getByTestId('agent-talk')).toBeVisible();
	await expect(detail()).toContainText(FIRST_HELPER);

	// Result: the helper's own summary
	const result = detail().getByTestId('agent-result');
	await expect(result.getByRole('heading', { name: 'Result' })).toBeVisible();
	await expect(result.getByTestId('agent-summary')).toContainText('Crawled 412 URLs');

	// Files: what it wrote, each with a Download
	const files = detail().getByTestId('agent-files');
	await expect(files.getByRole('heading', { name: /^Files/ })).toBeVisible();
	const rows = files.getByTestId('agent-file');
	await expect(rows).toHaveCount(2);
	for (const name of ['crawl.csv', 'sitemap.xml']) {
		await expect(rows.filter({ hasText: name })).toHaveCount(1);
		await expect(rows.filter({ hasText: name }).getByRole('link', { name: `Download ${name}` })).toBeVisible();
	}

	// Activity: there, but folded
	const activity = detail().getByTestId('agent-activity');
	await expect(activity).toBeVisible();
	await expect(activity).toHaveAttribute('data-open', 'false');
	await expect(activity.getByTestId('agent-step').first()).toBeHidden();

	// the order on the page: Result, then Files, then Activity
	const y = async (id: string) => (await detail().getByTestId(id).boundingBox())!.y;
	expect(await y('agent-result')).toBeLessThan(await y('agent-files'));
	expect(await y('agent-files')).toBeLessThan(await y('agent-activity'));

	// opening Activity shows the steps
	await activity.getByText('Activity', { exact: true }).click();
	await expect(activity).toHaveAttribute('data-open', 'true');
	await expect(activity.getByTestId('agent-step').first()).toBeVisible();
});

test('no ticking clock: nothing on the helper page says "Elapsed" or changes by itself', async () => {
	await expect(detail()).toBeVisible();
	await expect(detail()).not.toContainText(/elapsed/i);
	const before = await detail().innerText();
	await page.waitForTimeout(2_500);
	expect(await detail().innerText()).toBe(before);
});

test('the message box works after the helper finished; a follow-up starts a "Follow-up ·" task', async () => {
	const box = page.getByLabel(`Message ${FIRST_HELPER}`);
	await expect(box).toBeVisible();
	await expect(box).toBeEditable();
	await expect(page.getByTestId('agent-message-form')).toHaveAttribute('data-mode', 'followup');
	await expect(page.getByTestId('agent-message-form')).toContainText('Starts a follow-up in this chat');
	await expect(page.getByRole('button', { name: 'Start follow-up' })).toBeDisabled(); // nothing typed yet

	await box.fill('Please double-check the three broken links');
	await expect(page.getByRole('button', { name: 'Start follow-up' })).toBeEnabled();
	await page.getByRole('button', { name: 'Start follow-up' }).click();
	await expect(page.getByTestId('agent-message-form')).toContainText('Follow-up started');
	await expect(box).toHaveValue('');

	// the mock got a follow-up call for this helper
	const calls = await page.evaluate(
		() => (window as unknown as { __synusMockAgents: { action: string; body: { text?: string } }[] }).__synusMockAgents
	);
	expect(calls.some((c) => c.action === 'followup' && c.body.text === 'Please double-check the three broken links')).toBe(true);

	// back in the chat the follow-up answers
	await page.getByRole('button', { name: /^Back to/ }).click();
	await expect(page.getByText(/picking up where I left off/)).toBeVisible({ timeout: 30_000 });

	// and it is a task of its own, titled "Follow-up · <helper>", listed under Activity
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: /Inbox/ }).click();
	await expect(page).toHaveURL(/\/activity$/);
	await expect(page.getByRole('button', { name: /^Done/ })).toBeVisible();
	await page.getByRole('button', { name: /^Done/ }).click();
	await expect(page.getByTestId('activity-results').getByText(`Follow-up · ${FIRST_HELPER}`)).toBeVisible();
});
