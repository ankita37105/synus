import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

type Hooks = {
	fastOnboard(): Promise<void>;
	nodes(): { id: string; name: string }[];
	setNodeReadiness(id: string, p: { agent_ok?: boolean; install_phase?: string; no_model_key?: boolean }): void;
	sends(): { thread_id: string; node_id?: string; model?: string; content: string }[];
	responds(): { task_id: string; approval_id: string; decision: string; choice?: string; text?: string }[];
};
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

/** A fresh user with one online server ("Fast VPS") holding a model key. */
async function setup(browser: Browser, email: string, opts: { cloudKey?: boolean } = {}) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Vee');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('vee-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await expect(page.getByTestId('server-picker')).toContainText('Auto');
	if (opts.cloudKey) {
		// a key stored on Synus: lets "Run in Synus cloud this time" be offered
		await page.goto('/chat?settings=models');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/); // /chat lands on the default bot first
		await page.getByLabel('Provider', { exact: true }).selectOption('openai');
		await page.getByLabel('Label').fill('Cloud OpenAI');
		await page.getByLabel('API key').fill('sk-live-E2E-1234');
		await page.getByRole('button', { name: 'Test key' }).click();
		await expect(page.getByTestId('key-test-ok')).toContainText('The key works');
		await page.getByLabel('Available models').selectOption('gpt-4.1-mini');
		await page.getByRole('button', { name: 'Save key' }).click();
		await expect(page.getByText('Key saved on Synus.')).toBeVisible();
		await page.getByTestId('settings-close').click(); // the overlay is modal: close it before navigating
		// client-side navigation: the mock keeps the key's model list in memory only
		await page.getByRole('link', { name: 'New chat' }).first().click();
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	}
	return { ctx, page };
}

async function startChat(page: Page, text: string) {
	await page.getByLabel('Message').fill(text);
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
}
const send = async (page: Page, text: string) => {
	await page.getByLabel('Message').fill(text);
	await page.getByRole('button', { name: 'Send' }).click();
};
const stopGone = (page: Page) => expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 45_000 });

test.describe('chat on a server', () => {
	test('a server chat shows a locked server chip and follow-ups go to that server, not "auto"', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'pin-follow@example.com');
		const [node] = await mock(page, (m) => m.nodes());
		await startChat(page, 'Summarise the disk usage on my server');
		// the first message was "auto"; the chat is now on Fast VPS and the chip is locked (no menu)
		const chip = page.getByTestId('server-picker');
		await expect(chip).toHaveAttribute('data-locked', 'true');
		await expect(chip).toContainText('Fast VPS');
		await expect(chip).not.toHaveAttribute('aria-haspopup', 'menu');
		await expect(page.getByText(/Done\. I built a mobile-friendly/)).toBeVisible({ timeout: 45_000 });
		await stopGone(page);

		await send(page, 'Thanks, now check memory too');
		await expect(page.getByText('Thanks, now check memory too').first()).toBeVisible();
		const sends = await mock(page, (m) => m.sends());
		expect(sends.at(0)?.node_id).toBe('auto');
		expect(sends.at(-1)?.node_id).toBe(node!.id);
		await ctx.close();
	});

	test('a message sent during a server run steers it (same task, answered before it ends)', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'steer@example.com');
		const [node] = await mock(page, (m) => m.nodes());
		await startChat(page, 'Set up the project folder');
		await expect(page.getByText('Reading your request and planning the work').first()).toBeVisible({ timeout: 30_000 });
		await expect(page.getByRole('button', { name: 'Stop' })).toBeVisible();
		await send(page, 'Also use TypeScript please');
		await expect(page.getByText('Also use TypeScript please').first()).toBeVisible();
		// the composer sent the chat's server; the hub answered 202 with the running task (no second run)
		const sends = await mock(page, (m) => m.sends());
		expect(sends.at(-1)?.node_id).toBe(node!.id);
		await expect(page.getByText(/Got your follow-up: "Also use TypeScript please"/)).toBeVisible({ timeout: 45_000 });
		await expect(page.getByTestId('task')).toHaveCount(1);
		await stopGone(page);
		await ctx.close();
	});

	test('approval choices: once, session, always and deny; the choice goes to the hub', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'choices@example.com');
		await startChat(page, 'Restart my app, show me the choices');
		const card = page.getByTestId('approval');
		await expect(card).toBeVisible({ timeout: 30_000 });
		await expect(card).toContainText('Restart the web service?');
		await expect(card.getByRole('button', { name: /^Allow once/ })).toBeVisible();
		await expect(card.getByRole('button', { name: /^Allow this session/ })).toBeVisible();
		await expect(card.getByRole('button', { name: /^Always allow/ })).toBeVisible();
		await expect(card.getByRole('button', { name: /^Deny/ })).toBeVisible();
		await card.getByRole('button', { name: /^Always allow/ }).click();
		await expect(card).toContainText('Always allowed');
		await expect(card.getByRole('button')).toHaveCount(0);
		const last = (await mock(page, (m) => m.responds())).at(-1)!;
		expect(last).toMatchObject({ decision: 'approve', choice: 'always' });
		await expect(page.getByText('Done. You approved this (always).')).toBeVisible({ timeout: 30_000 });
		await ctx.close();
	});

	test('a privileged (root helper) approval shows the exact command and only offers once or deny', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'priv@example.com');
		await startChat(page, 'Please install nginx on the server');
		const card = page.getByTestId('approval');
		await expect(card).toBeVisible({ timeout: 30_000 });
		await expect(card).toHaveAttribute('data-kind', 'privileged');
		await expect(card).toContainText('System change');
		await expect(card.getByTestId('approval-command')).toHaveText('apt-get install -y nginx');
		await expect(card.getByTestId('privileged-details')).toContainText('apt install');
		await expect(card.getByTestId('privileged-details')).toContainText('nginx');
		// the hub listed session and always, but a system change is never remembered
		await expect(card.getByRole('button')).toHaveCount(2);
		await expect(card.getByRole('button', { name: /^Allow once/ })).toBeVisible();
		await card.getByRole('button', { name: /^Deny/ }).click();
		await expect(card).toContainText('Denied');
		expect((await mock(page, (m) => m.responds())).at(-1)).toMatchObject({ decision: 'deny', choice: 'deny' });
		await expect(page.getByText('Okay, I did not change anything (denied).')).toBeVisible({ timeout: 30_000 });
		await ctx.close();
	});

	test('a clarify question gets a reply box; the answer is sent as decision "answer"', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'clarify@example.com');
		await startChat(page, 'Ask me which domain to use');
		const card = page.getByTestId('clarify');
		await expect(card).toBeVisible({ timeout: 30_000 });
		await expect(card).toContainText('Which domain should I point at this server?');
		await expect(card.getByRole('button', { name: 'example.com' })).toBeVisible();
		await expect(card.getByRole('button', { name: 'Send answer' })).toBeDisabled();
		await card.getByTestId('clarify-input').fill('my.site');
		await card.getByRole('button', { name: 'Send answer' }).click();
		await expect(card.getByTestId('clarify-answer')).toHaveText('my.site');
		const last = (await mock(page, (m) => m.responds())).at(-1)!;
		expect(last).toMatchObject({ decision: 'answer', text: 'my.site' });
		expect(last.approval_id).toMatch(/^clr/);
		await expect(page.getByText('Thanks. I will use my.site.')).toBeVisible({ timeout: 30_000 });
		await ctx.close();
	});

	test('a suggested answer is one click', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'clarify-chip@example.com');
		await startChat(page, 'Clarify the domain with me');
		await page.getByTestId('clarify').getByRole('button', { name: 'my-app.dev' }).click();
		await expect(page.getByText('Thanks. I will use my-app.dev.')).toBeVisible({ timeout: 30_000 });
		await ctx.close();
	});
});

test.describe('server not ready (409 no_server_ready)', () => {
	test('names the server and the reason, keeps the draft on Wait, never falls back silently', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'notready-wait@example.com');
		const [node] = await mock(page, (m) => m.nodes());
		await startChat(page, 'Check the logs on my server');
		await expect(page.getByText(/Done\. I built a mobile-friendly/)).toBeVisible({ timeout: 45_000 });
		await stopGone(page);

		await mock(page, (m) => m.setNodeReadiness(m.nodes()[0]!.id, { agent_ok: false }));
		await send(page, 'And the disk too');
		const notice = page.getByTestId('not-ready-notice');
		await expect(notice).toBeVisible();
		await expect(notice).toHaveAttribute('data-reason', 'agent_down');
		await expect(page.getByTestId('not-ready-title')).toContainText('Your server Fast VPS is running, but its agent is not responding');
		// no key is stored on Synus: the cloud button is not offered, the user is pointed at adding one
		await expect(notice.getByRole('button', { name: 'Run in Synus cloud this time' })).toHaveCount(0);
		await expect(notice.getByRole('link', { name: 'Add a model key' })).toBeVisible();
		// the locked chip carries the same badge
		await expect(page.getByTestId('server-picker').getByTestId('server-badge')).toHaveText('Agent down');
		// Wait: the notice goes, the draft stays, nothing was sent anywhere else
		await notice.getByRole('button', { name: 'Wait' }).click();
		await expect(notice).toHaveCount(0);
		await expect(page.getByLabel('Message')).toHaveValue('And the disk too');
		const sends = await mock(page, (m) => m.sends());
		expect(sends.every((s) => s.node_id !== 'cloud')).toBe(true);
		expect(sends.at(-1)?.node_id).toBe(node!.id);

		// the server comes back: the same draft sends normally
		await mock(page, (m) => m.setNodeReadiness(m.nodes()[0]!.id, { agent_ok: true }));
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page.getByLabel('Message')).toHaveValue('');
		await expect(notice).toHaveCount(0);
		await ctx.close();
	});

	test('"Run in Synus cloud this time" re-sends once in the cloud and is not remembered on the chat', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'notready-cloud@example.com', { cloudKey: true });
		const [node] = await mock(page, (m) => m.nodes());
		await startChat(page, 'Summarise my server setup');
		await expect(page.getByText(/Done\. I built a mobile-friendly/)).toBeVisible({ timeout: 45_000 });
		await stopGone(page);

		await mock(page, (m) => m.setNodeReadiness(m.nodes()[0]!.id, { install_phase: 'installing_agent' }));
		await send(page, 'Now list the files');
		const notice = page.getByTestId('not-ready-notice');
		await expect(page.getByTestId('not-ready-title')).toContainText('Your server Fast VPS is still installing');
		await notice.getByRole('button', { name: 'Run in Synus cloud this time' }).click();
		// the same message went out again, to the cloud, and the composer is empty
		await expect(page.getByLabel('Message')).toHaveValue('');
		await expect(notice).toHaveCount(0);
		const sends = await mock(page, (m) => m.sends());
		const [failed, again] = sends.slice(-2);
		expect(failed).toMatchObject({ node_id: node!.id, content: 'Now list the files' });
		expect(again).toMatchObject({ node_id: 'cloud', content: 'Now list the files' });
		await expect(page.getByText('Now list the files').first()).toBeVisible();
		await stopGone(page);

		// next message: the chat is still on its server (the cloud choice was for one message only)
		await expect(page.getByTestId('server-picker')).toContainText('Fast VPS');
		await expect(page.getByTestId('server-picker')).toHaveAttribute('data-locked', 'true');
		await send(page, 'and one more');
		await expect(page.getByTestId('not-ready-notice')).toBeVisible();
		expect((await mock(page, (m) => m.sends())).at(-1)?.node_id).toBe(node!.id);
		await ctx.close();
	});

	test('the server picker marks servers that are not ready', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'badges@example.com');
		await mock(page, (m) => m.setNodeReadiness(m.nodes()[0]!.id, { agent_ok: false }));
		await page.goto('/chat/new');
		await openComposerOptions(page);
		await page.getByTestId('server-picker').click();
		const row = page.getByTestId('server-option').filter({ hasText: 'Fast VPS' });
		await expect(row).toHaveAttribute('data-ready', 'agent_down');
		await expect(row.getByTestId('server-badge')).toHaveText('Agent down');
		await page.keyboard.press('Escape');

		await mock(page, (m) => m.setNodeReadiness(m.nodes()[0]!.id, { agent_ok: true, install_phase: 'installing_deps' }));
		await page.goto('/chat/new');
		await openComposerOptions(page);
		await page.getByTestId('server-picker').click();
		await expect(page.getByTestId('server-option').filter({ hasText: 'Fast VPS' }).getByTestId('server-badge')).toHaveText('Installing');
		await ctx.close();
	});
});
