import { test, expect, type Browser, type Page } from '@playwright/test';
import { expectNoSecretsInStorage } from './helpers';

const CONNECTOR_KEY = 'exa-E2E-SECRET-key-5e91c7d2';

type MockHooks = {
	fastOnboard(): Promise<void>;
	setConnectorEnabled(type: string, on: boolean): void;
	connectors(): { id: string; type: string; label: string; catalog_id?: string }[];
};
async function hooks(page: Page) {
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
}
const call = <K extends keyof MockHooks>(page: Page, name: K, ...args: Parameters<MockHooks[K]>) =>
	page.evaluate(
		([n, a]) => (window as unknown as { __synusMock: Record<string, (...x: unknown[]) => unknown> }).__synusMock[n as string]!(...(a as unknown[])),
		[name, args] as const
	);

/** A fresh browser context with a newly signed-up user. */
async function signup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Connie');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('connie-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	return { ctx, page };
}

const builtin = (page: Page) => page.getByRole('list', { name: 'Built-in connectors' });
const card = (page: Page, name: string) => page.getByRole('listitem').filter({ has: page.getByRole('heading', { name, exact: true }) });

test.describe('connectors', () => {
	test('sidebar entry, browse, search (with aliases), category filter, built-ins', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'browse@example.com');
		await hooks(page);

		await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Connectors' }).click();
		await expect(page).toHaveURL(/settings=connectors$/);
		await expect(page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'Connectors' })).toHaveAttribute('aria-current', 'page');
		await expect(page.getByTestId('no-connectors')).toBeVisible();

		// the real catalog is large; every card says how it connects
		const grid = page.getByTestId('catalog-grid');
		await expect(grid.getByTestId('connector-card').first()).toBeVisible();
		expect(await grid.getByTestId('connector-card').count()).toBeGreaterThan(50);
		await expect(grid.getByText('Sign in', { exact: true }).first()).toBeVisible();
		await expect(grid.getByText('API key', { exact: true }).first()).toBeVisible();
		await expect(grid.getByText('Runs on your server', { exact: true }).first()).toBeVisible();
		// monogram when there is no icon
		await expect(grid.getByTestId('connector-icon').first()).toContainText(/^[A-Z0-9?]{1,2}$/);

		// search: name, then an alias (jira -> the Atlassian server)
		const search = page.getByLabel('Search connectors');
		await search.fill('exa search');
		await expect(grid.getByTestId('connector-card')).toHaveCount(1);
		await expect(card(page, 'Exa Search')).toBeVisible();
		await search.fill('jira');
		await expect(grid.getByTestId('connector-card').first()).toContainText('Atlassian');
		await search.fill('zzzz-nothing-matches');
		await expect(page.getByText('No connectors match')).toBeVisible();
		await search.fill('');

		// category chips narrow the list; "All" brings it back
		const all = await grid.getByTestId('connector-card').count();
		await page.getByRole('button', { name: 'Developer', exact: true }).click();
		await expect(page.getByRole('button', { name: 'Developer', exact: true })).toHaveAttribute('aria-pressed', 'true');
		const dev = await grid.getByTestId('connector-card').count();
		expect(dev).toBeGreaterThan(0);
		expect(dev).toBeLessThan(all);
		await page.getByRole('button', { name: 'All', exact: true }).click();
		await expect(grid.getByTestId('connector-card')).toHaveCount(all);

		// built-ins: Google is configured in the mock, GitHub is not
		const builtins = page.getByRole('list', { name: 'Built-in connectors' });
		await expect(builtins.getByRole('button', { name: 'Connect Google' })).toBeEnabled();
		await expect(builtins.getByText('Not configured on this Synus yet')).toBeVisible();
		await expect(builtins.getByRole('button', { name: 'Connect GitHub' })).toBeDisabled();
		await ctx.close();
	});

	test('connect an API-key connector: validation, rejected key, success; the key is never stored in the browser', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'apikey@example.com');
		await page.goto('/settings/connectors');
		await page.getByLabel('Search connectors').fill('exa search');
		await page.getByRole('button', { name: 'Connect Exa Search' }).click();

		const dialog = page.getByRole('dialog', { name: 'Connect Exa Search' });
		await expect(dialog).toBeVisible();
		await expect(dialog.getByText('Exa API key from dashboard.exa.ai')).toBeVisible(); // key_label help
		const docs = dialog.getByRole('link', { name: /Where do I find this key/ });
		await expect(docs).toHaveAttribute('href', /^https:\/\//);
		await expect(docs).toHaveAttribute('rel', /noopener/);

		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(dialog.getByText('Enter your API key.')).toBeVisible();

		// the service refuses the key: the dialog stays, the field is cleared
		await dialog.getByLabel('API key').fill('bad-key-0000');
		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(dialog.getByText('Exa Search rejected this key.')).toBeVisible();
		await expect(dialog.getByLabel('API key')).toHaveValue('');

		await dialog.getByLabel('API key').fill(CONNECTOR_KEY);
		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(dialog).toHaveCount(0);
		await expect(page.getByText('Exa Search connected.')).toBeVisible();

		const row = page.getByTestId('connector-row').filter({ hasText: 'Exa Search' });
		await expect(row).toContainText('Connected');
		await expect(row).toContainText('3 tools');
		await expect(card(page, 'Exa Search')).toContainText('Connected');
		await expect(page.getByRole('button', { name: 'Connect Exa Search', exact: true })).toHaveCount(0);

		await row.getByRole('button', { name: 'Test Exa Search' }).click();
		await expect(row.getByTestId('connector-test-result')).toContainText('Works. 3 tools available.');

		await expectNoSecretsInStorage(page, [CONNECTOR_KEY]);
		await ctx.close();
	});

	test('a connector with a per-tenant URL asks for each placeholder', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'template@example.com');
		await page.goto('/settings/connectors');
		await page.getByLabel('Search connectors').fill('freshdesk');
		await page.getByRole('button', { name: 'Connect Freshdesk' }).click();
		const dialog = page.getByRole('dialog', { name: 'Connect Freshdesk' });
		await expect(dialog.getByLabel('Subdomain')).toBeVisible();
		await dialog.getByLabel('API key').fill('fd-key-123');
		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(dialog.getByText('Enter your subdomain.')).toBeVisible();
		await dialog.getByLabel('Subdomain').fill('https://acme.freshdesk.com');
		await dialog.getByLabel('API key').fill('fd-key-123');
		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(dialog.getByText('Enter only the value, without https://.')).toBeVisible();
		await dialog.getByLabel('Subdomain').fill('acme');
		await dialog.getByLabel('API key').fill('fd-key-123');
		await dialog.getByRole('button', { name: 'Connect', exact: true }).click();
		await expect(page.getByText('Freshdesk connected.')).toBeVisible();
		await expect(page.getByTestId('connector-row').filter({ hasText: 'Freshdesk' })).toBeVisible();
		await ctx.close();
	});

	test('fake OAuth: Google sign-in returns with a toast, shows the account, test, disconnect', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'oauth@example.com');
		await page.goto('/settings/connectors');
		await builtin(page).getByRole('button', { name: 'Connect Google' }).click();

		const dialog = page.getByRole('dialog', { name: 'Connect Google' });
		await expect(dialog.getByRole('checkbox', { name: /gmail read/i })).toBeChecked();
		await expect(dialog.getByRole('checkbox', { name: /gmail send/i })).not.toBeChecked(); // side effects are opt-in
		await dialog.getByRole('checkbox', { name: /gmail send/i }).check();
		await dialog.getByRole('button', { name: 'Continue to Google' }).click();

		// back from the provider: toast, and the query string is cleaned up
		await expect(page.getByText('Google connected.')).toBeVisible();
		await expect(page).toHaveURL(/settings=connectors$/);
		const row = page.getByTestId('connector-row').filter({ hasText: 'Google' });
		await expect(row).toContainText('you@gmail.example');
		await expect(row).toContainText('10 tools');
		await expect(page.getByRole('list', { name: 'Built-in connectors' }).getByText('Ready to use')).toBeVisible();

		await row.getByRole('button', { name: 'Test Google' }).click();
		await expect(row.getByTestId('connector-test-result')).toContainText('Works. 10 tools available.');

		// a failed sign-in comes back as ?error=
		await page.goto('/settings/connectors?error=access_denied');
		await expect(page.getByText('You cancelled the sign-in, so nothing was connected.')).toBeVisible();
		await expect(page).toHaveURL(/settings=connectors$/);

		await page.getByRole('button', { name: 'Disconnect Google' }).click();
		const confirm = page.getByRole('dialog', { name: 'Disconnect Google?' });
		await expect(confirm).toBeVisible();
		await confirm.getByRole('button', { name: 'Disconnect' }).click();
		await expect(page.getByText('Google disconnected.')).toBeVisible();
		await expect(page.getByTestId('connector-row')).toHaveCount(0);
		await expect(page.getByTestId('no-connectors')).toBeVisible();
		await ctx.close();
	});

	test('activity log reads like a sentence; private mode needs the saved key to unlock', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'private@example.com');
		await page.goto('/settings/connectors');
		await builtin(page).getByRole('button', { name: 'Connect Google' }).click();
		await page.getByRole('dialog', { name: 'Connect Google' }).getByRole('button', { name: 'Continue to Google' }).click();
		await expect(page.getByText('Google connected.')).toBeVisible();

		// Activity: "Gmail used by server vps-3 for send_email at 14:02"
		await page.getByRole('button', { name: 'Activity', exact: true }).click();
		const rows = page.getByTestId('activity-row');
		await expect(rows.first()).toContainText(/Google used by server vps-3 for gmail_send at \d{2}:\d{2}/);
		await expect(page.getByTestId('activity-list')).toContainText('your cloud agent');
		await page.getByRole('button', { name: 'Accounts', exact: true }).click();

		// Private mode: the key is made in the browser, shown once, and needed to unlock again
		const row = page.getByTestId('connector-row').filter({ hasText: 'Google' });
		await row.getByRole('button', { name: 'Make Google private' }).click();
		const dialog = page.getByRole('dialog', { name: /Make Google private/ });
		await expect(dialog.getByTestId('private-preview-note')).toContainText('Private Vault integration is coming');
		const key = await dialog.getByLabel('Your key').inputValue();
		expect(key).toMatch(/^[A-Za-z0-9+/]{43}=$/);
		await expect(dialog.getByRole('button', { name: 'Make private' })).toBeDisabled(); // until the key is saved
		await dialog.getByLabel('I saved the key').check();
		await dialog.getByRole('button', { name: 'Make private' }).click();
		await expect(page.getByText('Google is private now.')).toBeVisible();
		await expect(row).toContainText('Private, unlocked');

		await row.getByRole('button', { name: 'Lock Google now' }).click();
		await expect(row).toContainText('Private, locked');
		await row.getByRole('button', { name: 'Unlock Google' }).click();
		const unlock = page.getByRole('dialog', { name: /Unlock Google/ });
		await unlock.getByLabel('Your key').fill(Buffer.alloc(32, 7).toString('base64'));
		await unlock.getByRole('button', { name: 'Unlock' }).click();
		await expect(unlock.getByText('That key does not open this connector.')).toBeVisible();
		await unlock.getByLabel('Your key').fill(key);
		await unlock.getByRole('button', { name: 'Unlock' }).click();
		await expect(page.getByText('Google unlocked for 15 minutes.')).toBeVisible();
		await expect(row).toContainText('Private, unlocked');

		await row.getByRole('button', { name: 'Turn off private mode for Google' }).click();
		await expect(row).not.toContainText('Private,');
		await expectNoSecretsInStorage(page, [key]);
		await ctx.close();
	});

	test('GitHub appears as configured only when the hub enables it', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'github@example.com');
		await page.goto('/settings/connectors');
		await hooks(page);
		await expect(builtin(page).getByRole('button', { name: 'Connect GitHub' })).toBeDisabled();
		await call(page, 'setConnectorEnabled', 'github', true);
		await page.reload();
		await expect(builtin(page).getByRole('button', { name: 'Connect GitHub' })).toBeEnabled();
		await builtin(page).getByRole('button', { name: 'Connect GitHub' }).click();
		await expect(page.getByText('GitHub connected.')).toBeVisible();
		await expect(page.getByTestId('connector-row').filter({ hasText: 'GitHub' })).toContainText('octo-you');
		await call(page, 'setConnectorEnabled', 'github', false);
		await ctx.close();
	});

	test('a connector that runs on your server: needs a server, lists env vars, links to the Env vault', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'nodelocal@example.com');
		await page.goto('/settings/connectors');
		await hooks(page);
		await page.getByLabel('Search connectors').fill('grafana');
		await card(page, 'Grafana').getByText('Runs on your server').waitFor();

		// no server yet: explained, and nothing can be started
		await page.getByRole('button', { name: 'Set up Grafana' }).first().click();
		let dialog = page.getByRole('dialog', { name: /Grafana runs on your server/ });
		await expect(dialog.getByTestId('node-local-noserver')).toContainText('Connect a server first');
		await expect(dialog.getByRole('button', { name: 'Ask my agent to set it up' })).toBeDisabled();
		await expect(dialog.getByTestId('node-local-env')).toContainText('GRAFANA_URL');
		await dialog.getByRole('button', { name: 'Close', exact: true }).first().click();

		// with a server: picker, env var list, link to the vault
		await call(page, 'fastOnboard');
		await page.reload();
		await page.getByLabel('Search connectors').fill('grafana');
		await page.getByRole('button', { name: 'Set up Grafana' }).first().click();
		dialog = page.getByRole('dialog', { name: /Grafana runs on your server/ });
		await expect(dialog.getByLabel('Server')).toContainText('Fast VPS');
		await expect(dialog.getByTestId('node-local-env')).toContainText('GRAFANA_SERVICE_ACCOUNT_TOKEN');
		await expect(dialog.getByRole('link', { name: 'Env vault' })).toHaveAttribute('href', '/settings/env');

		// hands a ready-made request to the composer (never sent automatically)
		await dialog.getByRole('button', { name: 'Ask my agent to set it up' }).click();
		await expect(page).toHaveURL(/\/chat$/);
		await expect(page.getByLabel('Message')).toHaveValue(/Set up the Grafana MCP server on this server/);
		await ctx.close();
	});

	test('custom MCP server: https only, auth modes, unreachable error, success', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'custom@example.com');
		await page.goto('/settings/connectors');
		await page.getByRole('button', { name: 'Add custom MCP server' }).click();
		const dialog = page.getByRole('dialog', { name: 'Add a custom MCP server' });

		await dialog.getByRole('button', { name: 'Add server' }).click();
		await expect(dialog.getByText('Give this server a name.')).toBeVisible();
		await expect(dialog.getByText('Enter the server URL.')).toBeVisible();

		await dialog.getByLabel('Name').fill('My tools');
		await dialog.getByLabel('Server URL').fill('http://mcp.example.com/mcp');
		await dialog.getByRole('button', { name: 'Add server' }).click();
		await expect(dialog.getByText('Use an https:// URL.')).toBeVisible();

		await dialog.getByRole('button', { name: 'Bearer token' }).click();
		await dialog.getByLabel('Server URL').fill('https://unreachable.example.com/mcp');
		await dialog.getByRole('button', { name: 'Add server' }).click();
		await expect(dialog.getByText('Enter the token.')).toBeVisible();
		await dialog.getByLabel('Token').fill('tok-123');
		await dialog.getByRole('button', { name: 'Add server' }).click();
		await expect(dialog.getByRole('alert')).toContainText('Could not reach that server');

		await dialog.getByRole('button', { name: 'Custom header' }).click();
		await expect(dialog.getByLabel('Header name')).toBeVisible();
		await dialog.getByLabel('Header name').fill('X-API-Key');
		await dialog.getByLabel('Server URL').fill('https://mcp.example.com/mcp');
		await dialog.getByLabel('Key').fill('k-123');
		await dialog.getByRole('button', { name: 'Add server' }).click();
		await expect(page.getByText('My tools connected.')).toBeVisible();
		const row = page.getByTestId('connector-row').filter({ hasText: 'My tools' });
		await expect(row).toContainText('MCP server');
		await expect(row).toContainText('3 tools');
		await ctx.close();
	});

	test('custom MCP server: Sign in (OAuth) connects after the redirect', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'custom-oauth@example.com');
		await page.goto('/settings/connectors');
		await page.getByRole('button', { name: 'Add custom MCP server' }).click();
		const dialog = page.getByRole('dialog', { name: 'Add a custom MCP server' });
		await dialog.getByLabel('Name').fill('Hosted');
		await dialog.getByLabel('Server URL').fill('https://mcp.example.com/mcp');
		await dialog.getByRole('button', { name: 'Sign in (OAuth)' }).click();
		await dialog.getByRole('button', { name: 'Continue to sign in' }).click();
		await expect(page.getByText('MCP server connected.')).toBeVisible();
		await expect(page.getByTestId('connector-row').filter({ hasText: 'Hosted' })).toBeVisible();
		await ctx.close();
	});

	test('chat: connector tool calls read nicely and a side-effect tool asks for approval with the action summary', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'chat-connector@example.com');
		await hooks(page);
		await call(page, 'fastOnboard');
		await page.goto('/settings/connectors');
		await builtin(page).getByRole('button', { name: 'Connect Google' }).click();
		await page.getByRole('dialog', { name: 'Connect Google' }).getByRole('button', { name: 'Continue to Google' }).click();
		await expect(page.getByText('Google connected.')).toBeVisible();

		await page.goto('/chat');
		await page.getByLabel('Message').fill('Email Sam the weekly update');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/chat\/[^/]+$/);

		// the Gmail search shows as a friendly step, not raw JSON
		const step = page.getByTestId('step').filter({ hasText: 'Searched Gmail' });
		await expect(step).toBeVisible({ timeout: 30_000 });
		await expect(step).toContainText('from:me newer_than:7d');
		await expect(step).toHaveAttribute('data-tool', 'gmail_search');

		// gmail_send needs approval, and the card says exactly what will happen
		const approval = page.getByTestId('approval');
		await expect(approval).toBeVisible({ timeout: 30_000 });
		await expect(approval).toHaveAttribute('data-tool', 'gmail_send');
		await expect(approval).toHaveAttribute('role', 'alert');
		await expect(approval.getByTestId('approval-action')).toContainText('Send an email');
		await expect(approval.getByTestId('approval-action')).toContainText('Gmail');
		const details = approval.getByTestId('approval-details');
		await expect(details).toContainText('sam@example.com');
		await expect(details).toContainText('Weekly update');
		await expect(details).toContainText('Hi Sam, here is the weekly update');
		await expect(approval.getByRole('button', { name: /^Approve: Send the weekly update/ })).toBeVisible();

		await approval.getByRole('button', { name: /^Approve:/ }).click();
		await expect(page.getByText('Approved', { exact: true })).toBeVisible();
		await expect(page.getByText('Done. I sent the weekly update to sam@example.com.')).toBeVisible({ timeout: 30_000 });
		await expect(page.getByTestId('task-announcer')).toContainText(/Task finished/);
		await ctx.close();
	});
});
