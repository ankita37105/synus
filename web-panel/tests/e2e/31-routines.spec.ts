import { test, expect, type Page } from '@playwright/test';

// Phase 2: routines (list, editor, test run, webhook triggers), the system lines a bot DM gets,
// and the legacy "Server jobs" page, all against the mock hub (src/lib/api/mock/routines.ts).

type Hooks = {
	__synusMock: {
		botMakesRoutine(name?: string): Promise<{ routine_id: string; thread_id: string }>;
		routines(): { id: string; name: string; enabled: boolean; created_by: string }[];
		nodes(): { id: string; status: string }[];
	};
};

async function openKitTab(page: Page) {
	await page.goto('/dev/kit');
	const tab = page.getByTestId('kit-routines-tab');
	await expect(tab.getByTestId('routine-row').first()).toBeVisible();
	return tab;
}

test('the tab lists the default bot routines and opens one', async ({ page }) => {
	const tab = await openKitTab(page);
	await expect(tab.getByTestId('routine-row')).toHaveCount(3);
	await expect(tab.getByTestId('routine-row').filter({ hasText: 'Morning inbox check' })).toHaveAttribute('data-enabled', 'true');
	await expect(tab.getByTestId('routine-row').filter({ hasText: 'Weekly spend review' })).toHaveAttribute('data-enabled', 'false');
	await tab.getByTestId('routine-row').filter({ hasText: 'Morning inbox check' }).click();
	await expect(tab.getByTestId('routine-editor')).toBeVisible();
	// run history comes from the hub
	await expect(tab.getByTestId('routine-run')).toHaveCount(3);
});

test('create a routine with a schedule, test run shows a run, toggle active, delete', async ({ page }) => {
	const tab = await openKitTab(page);
	await tab.getByTestId('routine-add').click();
	const ed = tab.getByTestId('routine-editor');
	await ed.getByLabel('Name').fill('Disk report');
	await ed.getByLabel('Instruction').fill('Report free disk space on every server.');
	await expect(ed.getByTestId('schedule-text')).toContainText(/9/);
	await ed.getByRole('button', { name: 'Save' }).click();
	await expect(page.getByText('Created “Disk report”.')).toBeVisible();
	await expect(ed.getByTestId('routine-run')).toHaveCount(0);

	// test run: a run row shows up (running, then posted)
	await ed.getByTestId('routine-test').click();
	await expect(ed.getByTestId('routine-run')).toHaveCount(1);
	await expect(ed.getByTestId('routine-run')).toHaveAttribute('data-outcome', 'posted');
	await expect(ed.getByTestId('routine-run')).toContainText('Test');

	// toggle Active (saved right away)
	const sw = ed.getByRole('switch', { name: 'Active' });
	await expect(sw).toHaveAttribute('aria-checked', 'true');
	await sw.click();
	await expect(sw).toHaveAttribute('aria-checked', 'false');
	await expect
		.poll(() => page.evaluate(() => (window as unknown as Hooks).__synusMock.routines().find((r) => r.name === 'Disk report')?.enabled))
		.toBe(false);

	// back to the list shows it off; delete it
	await ed.getByRole('button', { name: 'Back to routines' }).click();
	await expect(tab.getByTestId('routine-row').filter({ hasText: 'Disk report' })).toHaveAttribute('data-enabled', 'false');
	await tab.getByTestId('routine-row').filter({ hasText: 'Disk report' }).click();
	await tab.getByTestId('routine-delete').click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
	await expect(tab.getByTestId('routine-row').filter({ hasText: 'Disk report' })).toHaveCount(0);
});

test('a webhook trigger shows its token once, then only a hint', async ({ page }) => {
	const tab = await openKitTab(page);
	await tab.getByTestId('routine-row').filter({ hasText: 'Site uptime watch' }).click();
	const trg = tab.getByTestId('triggers');
	await expect(trg.getByTestId('trigger-empty')).toBeVisible();
	await trg.getByRole('button', { name: 'Add webhook trigger' }).click();
	await trg.getByLabel('Name').fill('GitHub pushes');
	await trg.getByLabel('Signing secret (optional)').fill('s3cret-value');
	await trg.getByRole('button', { name: 'Create trigger' }).click();

	const token = await trg.getByTestId('trigger-token').inputValue();
	expect(token.length).toBeGreaterThan(16);
	await expect(trg.getByTestId('trigger-url')).toHaveValue(new RegExp(`/hooks/${token}$`));
	await trg.getByRole('button', { name: 'Done' }).click();
	await expect(trg.getByTestId('trigger-token')).toHaveCount(0);

	const row = trg.getByTestId('trigger-row');
	await expect(row).toHaveCount(1);
	await expect(row).toContainText('GitHub pushes');
	await expect(row).toContainText('Signed');
	await expect(row).toContainText(`…${token.slice(-4)}`);
	await expect(row).not.toContainText(token);

	// reopen the routine: the list comes from the hub and never carries the token
	await tab.getByRole('button', { name: 'Back to routines' }).click();
	await tab.getByTestId('routine-row').filter({ hasText: 'Site uptime watch' }).click();
	await expect(tab.getByTestId('trigger-row')).toHaveCount(1);
	expect(await tab.innerText()).not.toContain(token);

	// change the rate limit after creation
	const rate = tab.getByTestId('trigger-per-hour');
	await expect(rate).toHaveValue('30');
	await rate.fill('120');
	await rate.blur();
	await tab.getByRole('button', { name: 'Back to routines' }).click();
	await tab.getByTestId('routine-row').filter({ hasText: 'Site uptime watch' }).click();
	await expect(tab.getByTestId('trigger-per-hour')).toHaveValue('120');

	// disable, delete
	const sw = tab.getByTestId('trigger-row').getByRole('switch');
	await sw.click();
	await expect(tab.getByTestId('trigger-row')).toHaveAttribute('data-enabled', 'false');
	await tab.getByTestId('trigger-delete').click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
	await expect(tab.getByTestId('trigger-row')).toHaveCount(0);
});

test('"Created routine" system line: Enable turns the routine on', async ({ page }) => {
	await page.goto('/chat');
	await page.waitForFunction(() => !!(window as unknown as Hooks).__synusMock);
	const made = await page.evaluate(() => (window as unknown as Hooks).__synusMock.botMakesRoutine('Overnight PR check'));
	await page.goto(`/chat/${made.thread_id}`);
	const line = page.getByTestId('routine-created');
	await expect(line.getByTestId('system-line')).toContainText('Created routine');
	await expect(line).toContainText('Overnight PR check');
	const card = line.getByTestId('choice-card');
	await expect(card).toContainText('Turn on “Overnight PR check”?');
	await card.getByTestId('choice-option').filter({ hasText: 'Enable' }).click();
	await expect(card).toHaveAttribute('data-state', 'done');
	await expect
		.poll(() => page.evaluate(() => (window as unknown as Hooks).__synusMock.routines().find((r) => r.name === 'Overnight PR check')?.enabled))
		.toBe(true);
	// after a reload the routine is on, so there is no question any more
	await page.reload();
	await expect(page.getByTestId('routine-created').getByTestId('system-line')).toBeVisible();
	await expect(page.getByTestId('routine-created').getByTestId('choice-card')).toHaveCount(0);
});

test('a test run posts a "From routine" line before the result', async ({ page }) => {
	const tab = await openKitTab(page);
	await tab.getByTestId('routine-row').filter({ hasText: 'Morning inbox check' }).click();
	await tab.getByTestId('routine-test').click();
	await expect(tab.getByTestId('routine-run').first()).toHaveAttribute('data-outcome', 'posted');
	const dm = await page.evaluate(() => (window as unknown as Hooks).__synusMock.botMakesRoutine('DM opener'));
	await page.goto(`/chat/${dm.thread_id}`);
	const ran = page.locator('[data-testid="system-line"][data-kind="routine_ran"]');
	await expect(ran.first()).toContainText('From routine');
	await expect(ran.first()).toContainText('Morning inbox check');
});

test('the cost chip shows this week usage', async ({ page }) => {
	await page.goto('/dev/kit');
	const chip = page.getByTestId('bot-usage');
	await expect(chip.first()).toContainText(/requests · .*tokens this week/);
});

test('/scheduled is now "Server jobs (legacy)" and moves a job to a routine', async ({ page }) => {
	await page.goto('/scheduled');
	await expect(page.getByRole('heading', { level: 1, name: 'Server jobs (legacy)' })).toBeVisible();
	await page.getByTestId('user-menu').click();
	await expect(page.getByRole('menuitem', { name: 'Server jobs (legacy)' })).toBeVisible();
	await page.keyboard.press('Escape');
	await expect(page.getByTestId('job-row').first()).toBeVisible();
	await page.getByRole('button', { name: 'Move Nightly backup of ~/synus/projects to a routine' }).click();
	await expect(page.getByTestId('move-routine-bot')).toBeVisible();
	await page.getByRole('dialog').getByRole('button', { name: 'Move to routine' }).click();
	await expect(page.getByText('Moved “Nightly backup of ~/synus/projects” to a routine.')).toBeVisible();
	await expect(page.getByTestId('job-row').filter({ hasText: 'Nightly backup' })).toContainText('Paused');
	await expect
		.poll(() => page.evaluate(() => (window as unknown as Hooks).__synusMock.routines().some((r) => r.name.startsWith('Nightly backup'))))
		.toBe(true);
});
