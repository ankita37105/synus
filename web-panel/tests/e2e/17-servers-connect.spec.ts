// U17: connect flow (install options, sudo password, host key type, phases, verify, key step)
// and a failed install with its persisted error and log, then Retry.
import { test, expect, type Browser, type Page } from '@playwright/test';

async function signup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Connector');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('connector-pass-123');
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
const nodeId = async (page: Page, name: string) =>
	((await mock(page, 'nodes')) as { id: string; name: string }[]).find((n) => n.name === name)!.id;

test('connect over SSH: options, sudo password, key type, phases, verify, then a model key step', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'connect@example.com');
	await page.goto('/servers');
	await page.getByRole('button', { name: 'Add server' }).first().click();
	const dialog = page.getByRole('dialog', { name: 'Add a server' });

	await dialog.getByLabel('Name', { exact: true }).fill('Alpha VPS');
	await dialog.getByLabel('Host').fill('203.0.113.50');
	// root needs no sudo password; another user gets the field
	await expect(dialog.getByLabel(/Sudo password/)).toHaveCount(0);
	await dialog.getByLabel('Username').fill('deploy');
	await dialog.getByLabel('SSH password').fill('ssh-pass-1');
	await expect(dialog.getByLabel(/Sudo password/)).toBeVisible();
	await dialog.getByLabel(/Sudo password/).fill('sudo-pass-1');

	await dialog.getByText('Install options').click();
	await dialog.getByLabel('Install Docker').check();
	await dialog.getByLabel(/Install browser libraries/).check();
	await expect(dialog.getByLabel(/install system packages/i)).toHaveCount(0);
	await expect(dialog.getByTestId('system-changes-note')).toContainText("asks for your approval in chat");
	await dialog.getByRole('button', { name: 'Connect', exact: true }).click();

	// host key: unknown type -> a command that lists every key; known type -> the matching file
	await expect(dialog.getByText('SHA256 fingerprint')).toBeVisible();
	await expect(dialog.getByTestId('keygen-command')).toContainText('/etc/ssh/ssh_host_*_key.pub');
	await ext(page, 'setFields', await nodeId(page, 'Alpha VPS'), { host_key_type: 'ssh-ed25519' });
	await expect(dialog.getByText('ED25519 key · SHA256 fingerprint')).toBeVisible();
	await expect(dialog.getByTestId('keygen-command')).toHaveText('ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub');

	await dialog.getByLabel('It matches. Trust this server.').check();
	await dialog.getByRole('button', { name: 'Trust and install' }).click();

	// phases, including connecting back to Synus and done
	const steps = dialog.getByRole('list', { name: 'Install progress' });
	await expect(steps).toContainText('Connecting to your server');
	await expect(steps).toContainText('Connecting to Synus');
	await expect(steps).toContainText('Done');

	const verify = dialog.getByRole('region', { name: 'Verify this server' });
	await expect(verify).toBeVisible({ timeout: 30_000 });
	await verify.getByLabel('It matches. Trust this server’s key.').check();
	await verify.getByRole('button', { name: 'Verify server' }).click();

	// then: a model key for the server
	const keyStep = dialog.getByRole('region', { name: 'Model key for this server' });
	await expect(keyStep).toContainText('Give it a model key');
	await expect(keyStep.getByRole('link', { name: 'Add a model key' })).toHaveAttribute('href', '/settings/models');
	await keyStep.getByRole('button', { name: 'Done' }).click();
	await expect(dialog).toHaveCount(0);
	const card = page.getByRole('article', { name: 'Alpha VPS' });
	await expect(card.getByTestId('verified')).toBeVisible();
	await expect(card.getByTestId('server-status')).toHaveText(/Online/);

	// SSH credentials were never persisted
	const dump = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
	for (const s of ['ssh-pass-1', 'sudo-pass-1']) expect(dump).not.toContain(s);
	await ctx.close();
});

test('failed install: persisted error and log on the card, wrong sudo password, failed retry, then retry succeeds', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'retry@example.com');
	const id = (await mock(page, 'addNode', 'Beta VPS')) as string;
	await ext(page, 'failInstall', id, 'apt_failed: E: Could not get lock /var/lib/dpkg/lock-frontend', '[synus-install] apt-get update\n[synus-install] E: Could not get lock /var/lib/dpkg/lock-frontend');
	await page.goto('/servers');

	// the card keeps the reason and the installer log
	const card = page.getByRole('article', { name: 'Beta VPS' });
	await expect(card.getByTestId('server-status')).toHaveText(/Install failed/);
	const err = card.getByTestId('card-install-error');
	await expect(err).toContainText('Installing system packages failed');
	await err.getByText('Install log').click();
	await expect(err.locator('pre')).toContainText('Could not get lock');

	// Retry: credentials again (never stored); a wrong sudo password is a clear error
	await err.getByRole('button', { name: 'Retry install' }).click();
	const dialog = page.getByRole('dialog', { name: 'Retry install on Beta VPS' });
	const form = dialog.getByRole('form', { name: 'Retry install' });
	await expect(form).toContainText('203.0.113.');
	await form.getByLabel('Username').fill('deploy');
	await form.getByLabel('SSH password').fill('ssh-pass-2');
	await form.getByLabel(/Sudo password/).fill('wrong-sudo');
	await form.getByRole('button', { name: 'Retry install' }).click();
	await expect(form.getByRole('alert')).toContainText('sudo rejected that password');

	// the next run fails while installing the agent: the flow shows why, with the log and Retry
	await ext(page, 'failNextInstall', 'agent_install_failed: uv sync exited with status 1', 'installing_agent');
	await form.getByLabel('SSH password').fill('ssh-pass-2');
	await form.getByLabel(/Sudo password/).fill('sudo-pass-2');
	await form.getByText('Install options').click();
	await form.getByLabel('Install Docker').check();
	await form.getByRole('button', { name: 'Retry install' }).click();
	const failed = dialog.getByRole('alert', { name: 'Install failed' });
	await expect(failed).toBeVisible({ timeout: 30_000 });
	await expect(failed.getByTestId('install-error')).toContainText('installing the agent failed');
	await expect(failed.getByTestId('install-log')).toContainText('Downloading agent bundle');
	const body = (await ext(page, 'lastBody')) as { username: string; auth: Record<string, string>; install_opts: Record<string, boolean> };
	expect(body.username).toBe('deploy');
	expect(body.install_opts).toEqual({ with_docker: true });
	expect(body.auth.password).toBe('[set]');

	// Retry inside the flow: same server, the options are kept
	await failed.getByRole('button', { name: 'Retry' }).click();
	await expect(form.getByLabel('Install Docker')).toBeChecked();
	await form.getByLabel('Username').fill('deploy');
	await form.getByLabel('SSH password').fill('ssh-pass-2');
	await form.getByRole('button', { name: 'Retry install' }).click();
	await expect(dialog.getByRole('list', { name: 'Install progress' })).toBeVisible();

	const verify = dialog.getByRole('region', { name: 'Verify this server' });
	await expect(verify).toBeVisible({ timeout: 30_000 });
	await verify.getByLabel('It matches. Trust this server’s key.').check();
	await verify.getByRole('button', { name: 'Verify server' }).click();
	await dialog.getByRole('region', { name: 'Model key for this server' }).getByRole('button', { name: 'Done' }).click();
	await expect(dialog).toHaveCount(0);
	await expect(card.getByTestId('server-status')).toHaveText(/Online/);
	await expect(card.getByTestId('card-install-error')).toHaveCount(0);
	await ctx.close();
});

test('resume picks the server this browser was connecting, not an older unverified one', async ({ browser }) => {
	const { ctx, page } = await signup(browser, 'resume@example.com');
	const old = (await mock(page, 'addNode', 'Old VPS')) as string;
	await page.waitForTimeout(20);
	await mock(page, 'addNode', 'New VPS');
	// this browser was connecting "Old VPS"
	await page.evaluate((nid) => sessionStorage.setItem('synus.connecting', nid), old);
	await page.goto('/onboarding');
	await expect(page.getByRole('region', { name: 'Verify this server' })).toBeVisible();
	await expect(page.getByText('Old VPS is online')).toBeVisible();
	// nothing remembered: the newest unverified server
	await page.evaluate(() => sessionStorage.removeItem('synus.connecting'));
	await page.reload();
	await expect(page.getByText('New VPS is online')).toBeVisible();
	await ctx.close();
});
