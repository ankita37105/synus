import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

type MockHooks = {
	fastOnboard(): Promise<void>;
	addNode(name: string, cpuPct?: number): Promise<string>;
	setInstallerStamped(v: boolean): void;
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
	await page.getByLabel('Name').fill('Skipper');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('skipper-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/); // onboarding is never forced
	return { ctx, page };
}

test.describe('skippable setup', () => {
	test('skip every onboarding step -> lands in /chat; checklist; friendly no-server notice and installer error', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'skip@example.com');

		// checklist on the chat empty state: three items, each linking to the right place
		const checklist = page.getByTestId('setup-checklist');
		await expect(checklist).toBeVisible();
		await expect(checklist.getByRole('link', { name: /Connect a server/ })).toHaveAttribute('href', '/settings/servers');
		await expect(checklist.getByRole('link', { name: /Add a model key/ })).toHaveAttribute('href', '/settings/models');
		await expect(checklist.getByRole('link', { name: /Name your bot/ })).toHaveAttribute('href', '/settings/account');
		await expect(checklist.locator('a[data-done="false"]')).toHaveCount(3);
		// not dismissible until everything is done
		await expect(checklist.getByRole('button', { name: 'Dismiss' })).toHaveCount(0);

		// the same checklist sits on top of Settings
		await page.getByRole('button', { name: 'Settings', exact: true }).click();
		await expect(page).toHaveURL(/settings=general$/);
		await expect(page.getByRole('dialog', { name: 'Settings' }).getByTestId('setup-checklist')).toBeVisible();
		await page.keyboard.press('Escape');

		// every onboarding step has "Skip for now"
		await page.goto('/onboarding');
		await expect(page.getByRole('heading', { name: 'Connect your server' })).toBeVisible();
		await page.getByRole('button', { name: 'Skip for now' }).click();
		await expect(page.getByRole('heading', { name: 'Add a model key' })).toBeVisible();
		await page.getByRole('button', { name: 'Skip for now' }).click();
		await expect(page.getByRole('heading', { name: 'Name your bot' })).toBeVisible();
		await page.getByRole('button', { name: 'Skip for now' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);

		// "Skip setup" in the header leaves at any point
		await page.goto('/onboarding');
		await page.getByRole('button', { name: 'Skip setup' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);

		// no server: the hub answers 409 no_server_available -> friendly inline notice, text is kept
		await page.getByLabel('Message').fill('hello there');
		await page.getByRole('button', { name: 'Send' }).click();
		const notice = page.getByTestId('no-server-notice');
		await expect(notice).toBeVisible();
		await expect(notice).not.toContainText(/409|no_server_available/);
		await expect(page.getByLabel('Message')).toHaveValue('hello there');
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
		await notice.getByRole('link', { name: 'Connect a server' }).click();
		await expect(page).toHaveURL(/settings=servers$/);

		// Settings > Servers: add-server flow; installer not stamped -> non-technical message
		await expect(page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'Servers' })).toHaveAttribute('aria-current', 'page');
		await expect(page.getByText('No servers yet')).toBeVisible();
		await hooks(page);
		await call(page, 'setInstallerStamped', false);
		await page.getByRole('button', { name: 'Add server' }).first().click();
		await page.getByRole('button', { name: 'Run one command', exact: true }).click();
		await page.getByLabel('Name', { exact: true }).fill('Later VPS');
		await page.getByRole('button', { name: 'Get install command' }).click();
		const alert = page.getByRole('alert');
		await expect(alert).toContainText('Server connections are being set up by the Synus team — please try again later.');
		await expect(alert).not.toContainText(/installer|stamp/i);
		await ctx.close();
	});
});

test.describe('projects and multiple servers', () => {
	test('servers in Settings, projects CRUD, auto server pick, pinned project, child tasks, move while busy', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'projects@example.com');
		await hooks(page);
		await call(page, 'fastOnboard'); // "Fast VPS" + model key
		// a busier second server, so "Auto (best available)" deterministically picks Fast VPS
		await call(page, 'addNode', 'Second VPS', 90);
		await page.goto('/chat?settings=servers');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=servers$/); // /chat lands on the default bot first

		// ---- Settings > Servers lists every server with a verify flow each ----
		await expect(page.getByRole('heading', { name: 'Fast VPS' })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Second VPS' })).toBeVisible();
		await expect(page.getByRole('region', { name: 'Verify this server' })).toHaveCount(2);
		await expect(page.getByRole('button', { name: 'Remove' })).toHaveCount(2);
		await expect(page.getByRole('button', { name: 'Add server' }).first()).toBeVisible();
		// the sidebar keeps its own Servers page (the Settings window is modal: close it first)
		await page.getByTestId('settings-close').click();
		await page.getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Servers' }).click();
		await expect(page).toHaveURL(/\/servers$/);
		await expect(page.getByRole('heading', { name: 'Second VPS' })).toBeVisible();

		// ---- create projects ----
		await page.getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Projects' }).click();
		await expect(page).toHaveURL(/\/projects$/);
		await expect(page.getByText('No projects yet')).toBeVisible();

		await page.getByLabel('Name', { exact: true }).fill('   ');
		await page.getByRole('button', { name: 'Create', exact: true }).click();
		await expect(page.getByRole('alert')).toContainText('name');

		await page.getByLabel('Name', { exact: true }).fill('Alpha');
		await page.getByRole('button', { name: 'Create', exact: true }).click();
		const alpha = page.getByTestId('project-card').filter({ hasText: 'Alpha' });
		await expect(alpha).toBeVisible();
		await expect(alpha.getByTestId('project-server')).toContainText('Auto');
		await expect(alpha).toContainText('Active');

		await page.getByLabel('Name', { exact: true }).fill('Beta');
		await page.getByLabel('Server', { exact: true }).selectOption({ label: 'Second VPS' });
		await page.getByRole('button', { name: 'Create', exact: true }).click();
		const beta = page.getByTestId('project-card').filter({ hasText: 'Beta' });
		await expect(beta.getByTestId('project-server')).toContainText('Second VPS');

		// ---- composer: Project picker (quick chat default) + Server picker (Auto default) ----
		await page.getByRole('link', { name: 'New chat' }).first().click();
		await openComposerOptions(page);
		const projectPicker = page.getByTestId('project-picker');
		await expect(projectPicker).toHaveAttribute('aria-label', 'Project: Quick chat');
		const serverPicker = page.getByTestId('server-picker');
		await expect(serverPicker).toHaveAttribute('aria-label', 'Server: Auto (best available)');
		await serverPicker.click();
		await expect(page.getByRole('menuitemradio', { name: 'Auto (best available)' })).toHaveAttribute('aria-checked', 'true');
		await expect(page.getByRole('menuitemradio', { name: 'Second VPS' })).toBeVisible();
		await page.keyboard.press('Escape');

		await projectPicker.click();
		await page.getByRole('menuitemradio', { name: /^Alpha/ }).click();
		await expect(projectPicker).toHaveAttribute('aria-label', 'Project: Alpha');
		// Beta is pinned to a server, so choosing it replaces the picker with that server
		await projectPicker.click();
		await page.getByRole('menuitemradio', { name: /^Beta/ }).click();
		await expect(page.getByTestId('server-picker')).toHaveText(/Second VPS/);
		await expect(page.getByTestId('server-picker')).not.toHaveAttribute('aria-label', /.+/);
		await projectPicker.click();
		await page.getByRole('menuitemradio', { name: /^Alpha/ }).click();

		// ---- send: Auto picks the least busy server, pins the project, delegates a child task ----
		await page.getByLabel('Message').fill('Please delegate a health check of staging to another server');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		await expect(page.getByTestId('project-chip')).toContainText('Alpha');
		await expect(page.getByTestId('server-picker')).toHaveText(/Fast VPS/); // Alpha is now pinned to it


		const parent = page.getByTestId('task');
		await expect(parent.getByTestId('task-server').first()).toHaveText(/Fast VPS/);
		const child = page.getByTestId('child-task');
		await expect(child).toBeVisible({ timeout: 30_000 });
		await expect(child).toContainText('Delegated');
		await expect(child.getByTestId('task-server')).toHaveText(/Second VPS/);
		// nested: the child lives inside the parent task block
		await expect(parent.getByTestId('child-task')).toHaveCount(1);

		// ---- a busy project cannot be moved ----
		await page.getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Projects' }).click();
		await expect(alpha.getByTestId('project-server')).toContainText('Fast VPS');
		await expect(alpha.getByRole('button', { name: /^Move .* to another server$/ })).toBeDisabled();
		await expect(alpha).toContainText('Working');
		// ... until the task finishes
		await expect(alpha.getByRole('button', { name: /^Move .* to another server$/ })).toBeEnabled({ timeout: 60_000 });
		await expect(alpha).not.toContainText('Working');

		await alpha.getByRole('button', { name: /^Move .* to another server$/ }).click();
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByLabel('Move to')).toHaveValue(/.+/);
		await dialog.getByRole('button', { name: 'Move project' }).click();
		await expect(alpha.getByTestId('project-server')).toContainText('Second VPS');

		// ---- archive and delete ----
		await beta.getByRole('button', { name: 'Archive' }).click();
		const archived = page.getByRole('list', { name: 'Archived projects' });
		await expect(archived).toContainText('Beta');
		await archived.getByRole('button', { name: 'Delete' }).click();
		await page.getByRole('dialog').getByRole('button', { name: 'Delete project' }).click();
		await expect(page.getByTestId('project-card').filter({ hasText: 'Beta' })).toHaveCount(0);
		await expect(alpha).toBeVisible();

		await ctx.close();
	});
});
