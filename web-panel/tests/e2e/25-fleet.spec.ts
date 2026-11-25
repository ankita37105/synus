// Fleet: the same job on many servers. Lanes in the chat (status, attempt badge, Stop) and the
// Servers section (tags, roles, delegation switch). Uses the mock hub (window.__synusMockFleet).
import { test, expect, type Browser, type Page } from '@playwright/test';

type Hooks = Record<string, (...a: unknown[]) => unknown>;
const hub = (page: Page, name: string, ...args: unknown[]) =>
	page.evaluate(([n, a]) => (window as unknown as { __synusMock: Hooks }).__synusMock[n as string]!(...(a as unknown[])), [name, args] as const);
const fleet = (page: Page, name: string, ...args: unknown[]) =>
	page.evaluate(([n, a]) => (window as unknown as { __synusMockFleet: Hooks }).__synusMockFleet[n as string]!(...(a as unknown[])), [name, args] as const);

/** A fresh user with one online server holding a model key. */
async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Fleeter');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('fleeter-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await hub(page, 'fastOnboard');
	return { ctx, page };
}

test.describe('fleet', () => {
	test('lanes: one per server, status, attempt badge after a move, Stop', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'lanes@example.com');
		await page.goto('/chat/new');
		await page.getByLabel('Message').fill('check orders on all my servers');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		const threadId = page.url().split('/').pop()!;
		await page.waitForFunction(() => !!(window as unknown as { __synusMockFleet?: unknown }).__synusMockFleet);

		const planId = (await fleet(page, 'seedPlan', threadId, [
			{ label: 'vps-1', status: 'running' },
			{ label: 'vps-2', status: 'done', summary: '3 new orders' },
			{ label: 'vps-3', status: 'running', target: 'tag:web' }
		])) as string;

		const plan = page.getByTestId('plan-lanes');
		await expect(plan).toBeVisible({ timeout: 20_000 }); // the first poll after an empty answer comes ~10 s later
		await expect(plan).toContainText('Running on 3 servers');
		const lanes = plan.getByTestId('lane');
		await expect(lanes).toHaveCount(3);
		await expect(lanes.nth(0).getByTestId('lane-status')).toHaveText('Working');
		await expect(lanes.nth(1).getByTestId('lane-status')).toHaveText('Done');
		await expect(lanes.nth(1).getByRole('button', { name: /^Stop/ })).toHaveCount(0);
		await expect(lanes.nth(0).getByTestId('lane-attempt')).toHaveCount(0);

		// vps-3 loses its server: the lane is retried on another one (attempt 2)
		await fleet(page, 'setLane', planId, 'vps-3', { attempt: 2, task_id: 'task-retry', status: 'running' });
		await expect(lanes.nth(2).getByTestId('lane-attempt')).toHaveText('Attempt 2', { timeout: 10_000 });

		// a lane that waits for a resource says why
		await fleet(page, 'setLane', planId, 'vps-1', { status: 'queued', waiting: 'waiting for site:shop.example (held by vps-2)' });
		await expect(lanes.nth(0).getByTestId('lane-status')).toHaveText('Waiting', { timeout: 10_000 });
		await expect(lanes.nth(0)).toContainText('held by vps-2');

		// Stop a lane
		await lanes.nth(2).getByRole('button', { name: 'Stop vps-3' }).click();
		await expect(lanes.nth(2).getByTestId('lane-status')).toHaveText('Stopped', { timeout: 10_000 });
		await expect(lanes.nth(2).getByRole('button', { name: /^Stop/ })).toHaveCount(0);
		const stopped = ((await fleet(page, 'plans')) as { lanes: { label: string; status: string }[] }[])[0]!.lanes.find((l) => l.label === 'vps-3');
		expect(stopped?.status).toBe('stopped');
		await ctx.close();
	});

	test('servers section: tags and role, the delegation switch, resources in use', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'servers@example.com');
		await hub(page, 'addNode', 'Web VPS');
		await page.goto('/chat?settings=servers');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=servers$/); // /chat lands on the default bot first
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByTestId('fleet-intro')).toBeVisible();

		const card = dialog.getByRole('article', { name: 'Web VPS' });
		await expect(card.getByTestId('server-tags')).toContainText('No tags yet');
		await card.getByRole('button', { name: 'Edit tags for Web VPS' }).click();
		await card.getByTestId('tag-input').fill('Web');
		await card.getByTestId('tag-input').press('Enter');
		await card.getByTestId('tag-input').fill('eu');
		await card.getByTestId('tag-input').press(',');
		await card.getByTestId('tag-input').fill('has space');
		await card.getByTestId('tag-input').press('Enter');
		await expect(card.getByRole('alert')).toContainText('one short word');
		await card.getByTestId('tag-input').fill('');
		await card.getByTestId('role-input').fill('web');
		await card.getByRole('button', { name: 'Save' }).click();
		const tags = card.getByTestId('server-tags');
		await expect(tags).toContainText('role: web');
		await expect(tags).toContainText('eu');
		await expect(tags).toContainText('web');

		// the delegation switch
		const sw = card.getByRole('switch', { name: /Accept tasks from my other servers/ });
		await expect(sw).toHaveAttribute('aria-checked', 'true');
		await sw.click();
		await expect(sw).toHaveAttribute('aria-checked', 'false');

		// resources the parallel tasks hold right now
		await fleet(page, 'setClaims', [
			{ resource: 'site:shop.example', holder: 'plan:p:vps-1', label: 'vps-1', node_id: 'n', created_at: '', expires_at: '' }
		]);
		await page.getByTestId('settings-nav-models').click(); // leave and come back: the section reloads its data
		await page.getByTestId('settings-nav-servers').click();
		await expect(page.getByRole('dialog').getByTestId('fleet-claims')).toContainText('site:shop.example');
		await ctx.close();
	});
});
