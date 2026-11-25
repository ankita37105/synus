// U17: the server detail page: health, versions and the update result, logs, restart.
import { test, expect, type Browser, type Page } from '@playwright/test';

async function signup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Detailer');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('detailer-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	// the nodes hooks exist once a servers page has loaded
	await page.goto('/servers');
	await page.waitForFunction(() => !!(window as unknown as { __synusMockNodes?: unknown }).__synusMockNodes);
	return { ctx, page };
}
type Hooks = Record<string, (...a: unknown[]) => unknown>;
const mock = (page: Page, name: string, ...args: unknown[]) =>
	page.evaluate(([n, a]) => (window as unknown as { __synusMock: Hooks }).__synusMock[n as string]!(...(a as unknown[])), [name, args] as const);
const ext = (page: Page, name: string, ...args: unknown[]) =>
	page.evaluate(([n, a]) => (window as unknown as { __synusMockNodes: Hooks }).__synusMockNodes[n as string]!(...(a as unknown[])), [name, args] as const);

test('detail page: versions and update result, logs, restart, older link', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'detail@example.com');
	const id = (await mock(page, 'addNode', 'Gamma VPS')) as string;
	await ext(page, 'setFields', id, {
		link_version: '0.3.3',
		agent_ok: true,
		caps: ['steer', 'diagnostics'],
		update_failed: { agent: '0.2.0' },
		install_opts: { with_docker: true },
		install_phase: 'done',
		os: 'ubuntu 24.04',
		arch: 'amd64'
	});
	await page.goto('/servers');
	await page.getByRole('link', { name: 'Details for Gamma VPS' }).click();
	await expect(page).toHaveURL(new RegExp(`/servers/${id}$`));
	await expect(page.getByRole('heading', { name: 'Gamma VPS', level: 1 })).toBeVisible();
	await expect(page.getByText('ubuntu 24.04 · amd64')).toBeVisible();
	await expect(page.getByTestId('agent-health')).toHaveText('Running');

	// versions and the last update's result
	const versions = page.getByTestId('versions');
	await expect(versions).toContainText('v0.1.0');
	await expect(versions).toContainText('v0.3.3');
	await expect(versions).toContainText('mock'); // the hub's own version
	await expect(page.getByTestId('update-result')).toContainText('Updating the agent to v0.2.0 failed');
	await expect(page.getByRole('region', { name: 'Install' })).toContainText('Options: Docker');
	await expect(page.getByTestId('old-link')).toHaveCount(0);

	// logs, by unit, redacted
	await page.getByRole('button', { name: 'Load logs' }).click();
	const logs = page.getByTestId('node-logs');
	await expect(logs).toContainText('api_server listening');
	await expect(logs).toContainText('OPENAI_API_KEY=[redacted]');
	await page.getByRole('group', { name: 'Log' }).getByRole('button', { name: 'Link' }).click();
	await expect(logs).toContainText('connected to hub');

	// restart the agent (asks first)
	await page.getByRole('button', { name: 'Restart agent' }).click();
	const confirm = page.getByRole('dialog', { name: 'Restart the agent on Gamma VPS?' });
	await confirm.getByRole('button', { name: 'Restart agent' }).click();
	await expect(confirm).toHaveCount(0);
	await expect(page.getByTestId('restart-result')).toContainText('Agent restarted');
	await expect(page.getByTestId('agent-health')).toHaveText('Down');
	await expect(page.getByTestId('agent-health')).toHaveText('Running');
	expect(await ext(page, 'restarts')).toBe(1);

	// an older link: no logs, a clear note
	await ext(page, 'setLogsUnsupported', true);
	await ext(page, 'setFields', id, { caps: ['steer'] });
	await expect(page.getByTestId('old-link')).toBeVisible();
	await page.getByRole('button', { name: 'Refresh' }).click();
	await expect(page.getByRole('region', { name: 'Logs' }).getByRole('alert')).toContainText('older Synus link');

	// offline: logs and restart are unavailable
	await mock(page, 'setNodeStatus', id, 'offline');
	await expect(page.getByTestId('detail-status')).toHaveText(/Offline/);
	await expect(page.getByRole('button', { name: 'Restart agent' })).toBeDisabled();
	await ctx.close();
});

test('detail page: a failed install shows the reason and log, with Retry and Repair', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'detail-fail@example.com');
	const id = (await mock(page, 'addNode', 'Delta VPS')) as string;
	await ext(page, 'failInstall', id, 'low_disk: only 2 GB free', '[synus-install] SYNUS_ERROR low_disk only 2 GB free', 'connecting');
	await page.goto(`/servers/${id}`);
	await expect(page.getByTestId('detail-status')).toHaveText(/Install failed/);
	await expect(page.getByTestId('detail-install-error')).toHaveText('only 2 GB free'); // unknown code: the hub's message
	await expect(page.getByRole('region', { name: 'Install' }).locator('pre')).toContainText('SYNUS_ERROR low_disk');
	await page.getByRole('button', { name: 'Repair' }).click();
	await expect(page.getByRole('dialog', { name: 'Repair Delta VPS' })).toBeVisible();
	await page.getByRole('dialog', { name: 'Repair Delta VPS' }).getByRole('button', { name: 'Cancel' }).click();
	await page.getByRole('button', { name: 'Retry install' }).click();
	await expect(page.getByRole('dialog', { name: 'Retry install on Delta VPS' })).toBeVisible();
	await ctx.close();
});

test('detail page: accept-work-from-other-servers toggle', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'detail-deleg@example.com');
	const id = (await mock(page, 'addNode', 'Eta VPS')) as string;
	await page.goto(`/servers/${id}`);
	const box = page.getByTestId('accept-delegations');
	await expect(box).toBeChecked();
	await box.uncheck();
	await expect(box).not.toBeChecked();
	// the mock saves the setting a moment later
	await page.waitForFunction(() => (localStorage.getItem('synus.mock.state') ?? '').includes('"no_delegations":true'));
	await page.reload();
	await expect(page.getByTestId('accept-delegations')).not.toBeChecked();
	await ctx.close();
});
