import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

// "Keep working" (a mission): the agent goes on in cycles on a chat's goal. Run against the mock
// (VITE_MOCK): a cycle runs every ~8 s (src/lib/api/mock/missions.ts, MOCK_CYCLE_MS) and a goal that
// mentions e-mail/Gmail blocks on cycle 2 ("Connect Gmail").

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

/** A fresh user with one online server ("Fast VPS") that holds a model key. */
async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Missy');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('missy-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await page.goto('/chat/new');
	await openComposerOptions(page);
	await expect(page.getByTestId('server-picker')).toContainText('Auto');
	return { ctx, page };
}

/** Turn "Keep working" on and send the goal as the first message of a new chat. */
async function startMission(page: Page, goal: string) {
	const keep = page.getByTestId('keep-working');
	await expect(keep).toHaveAttribute('aria-pressed', 'false');
	await keep.click();
	await expect(keep).toHaveAttribute('aria-pressed', 'true');
	await page.getByLabel('Message').fill(goal);
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
}

const bar = (page: Page) => page.getByTestId('mission-bar');
const meta = (page: Page) => bar(page).getByTestId('mission-meta');
const cycleOf = async (page: Page) => Number(/cycle (\d+)/.exec((await meta(page).textContent()) ?? '')?.[1] ?? 0);

test.describe('missions (Keep working)', () => {
	test('the toggle starts a mission, the bar shows cycles advancing, Pause / Resume / Stop work', async ({ browser }) => {
		test.setTimeout(240_000);
		const { ctx, page } = await setup(browser, 'mission-main@example.com');
		const goal = 'Keep the tracker up to date and work through the open items';
		await startMission(page, goal);

		// the mission bar appears with the goal and a working state
		await expect(bar(page)).toBeVisible();
		await expect(bar(page)).toHaveAttribute('data-state', 'active');
		await expect(bar(page)).toContainText('Working');
		await expect(bar(page).getByTestId('mission-summary')).toContainText(goal);
		await expect(bar(page).getByTestId('mission-pause')).toBeVisible();
		await expect(bar(page).getByTestId('mission-resume')).toHaveCount(0);
		await openComposerOptions(page);
		await expect(page.getByTestId('keep-working')).toHaveAttribute('aria-pressed', 'true'); // stays on for a running mission

		// cycles start when the first task has ended, then one about every 8 s in the mock
		await expect(meta(page)).toContainText('cycle 1', { timeout: 90_000 });
		await expect(meta(page)).toContainText('cycle 2', { timeout: 45_000 });
		// each finished cycle is one line in the transcript with its short report
		await expect(page.getByTestId('mission-cycle').filter({ hasText: 'Mission · cycle 1' })).toBeVisible({ timeout: 30_000 });
		await expect(page.getByTestId('mission-cycle').first().getByTestId('mission-report')).toContainText(/^Cycle \d+:/);
		// the chevron opens the full goal and the last report
		await bar(page).getByTestId('mission-expand').click();
		await expect(bar(page).getByTestId('mission-goal')).toContainText(goal);
		await expect(bar(page).getByTestId('mission-report')).toContainText('Last report:');
		await bar(page).getByTestId('mission-expand').click();

		// Pause: the state flips, the next-run text goes, and no new cycle starts
		await bar(page).getByTestId('mission-pause').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'paused');
		await expect(bar(page)).toContainText('Paused');
		await expect(bar(page).getByTestId('mission-resume')).toBeVisible();
		await expect(bar(page).getByTestId('mission-pause')).toHaveCount(0);
		await expect(meta(page)).not.toContainText('next run');
		await page.waitForTimeout(3_000); // a cycle that was already running winds down
		const frozen = await cycleOf(page);
		await page.waitForTimeout(10_000); // longer than one 8 s cycle
		expect(await cycleOf(page)).toBe(frozen);

		// Resume: back to work, and the cycle counter moves again
		await bar(page).getByTestId('mission-resume').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'active');
		await expect(meta(page)).toContainText(`cycle ${frozen + 1}`, { timeout: 45_000 });

		// the composer's own Keep working button pauses a running mission too
		await openComposerOptions(page);
		await page.getByTestId('keep-working').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'paused');
		await expect(page.getByTestId('keep-working')).toHaveAttribute('aria-pressed', 'false');
		await bar(page).getByTestId('mission-resume').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'active');

		// Stop: the mission is finished for good; it can only be started again
		await bar(page).getByTestId('mission-stop').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'done');
		await expect(bar(page)).toContainText('Finished');
		await expect(bar(page).getByTestId('mission-stop')).toHaveCount(0);
		await expect(bar(page).getByTestId('mission-resume')).toHaveText('Start again');
		await openComposerOptions(page);
		await expect(page.getByTestId('keep-working')).toHaveAttribute('aria-pressed', 'false');
		await ctx.close();
	});

	test('a goal that needs Gmail blocks the mission and asks for the connection', async ({ browser }) => {
		test.setTimeout(240_000);
		const { ctx, page } = await setup(browser, 'mission-blocked@example.com');
		await startMission(page, 'Keep sorting my email and tell me what is important');

		// cycle 2 reports that it needs Gmail: the bar says "Needs you" and offers Connect
		await expect(bar(page)).toHaveAttribute('data-state', 'blocked', { timeout: 120_000 });
		await expect(bar(page)).toContainText('Needs you');
		const needs = bar(page).getByTestId('mission-needs');
		await expect(needs).toContainText('Connect Gmail');
		await expect(needs.getByRole('link', { name: 'Connect' })).toHaveAttribute('href', '/connectors');
		// a blocked mission has no next run and can still be stopped
		await expect(meta(page)).not.toContainText('next run');
		await expect(bar(page).getByTestId('mission-stop')).toBeVisible();
		await bar(page).getByTestId('mission-stop').click();
		await expect(bar(page)).toHaveAttribute('data-state', 'done');
		await expect(bar(page).getByTestId('mission-needs')).toHaveCount(0);
		await ctx.close();
	});
});
