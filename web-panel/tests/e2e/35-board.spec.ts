import { test, expect, type Browser, type Page } from '@playwright/test';

// Phase 6 against the mock (src/lib/api/mock/board.ts): a project board (add, move, Blocked with a
// reason, drag and drop), the Inbox, the bot work log and the daily brief.

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1400, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Board');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('board-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	return { ctx, page };
}

const col = (page: Page, status: string) => page.locator(`[data-testid="board-column"][data-status="${status}"]`);
const nav = (page: Page) => page.getByRole('navigation', { name: 'Main' });

test.describe('board, Inbox, work log and brief', () => {
	test('project board: add, move, Blocked needs a reason, drag and drop; the Inbox lists the blocked item', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'board@example.com');

		// a project, then its board from the projects page
		await page.goto('/projects');
		await page.getByLabel('Name', { exact: true }).fill('Roadmap');
		await page.getByRole('button', { name: 'Create', exact: true }).click();
		await expect(page.getByTestId('project-card').filter({ hasText: 'Roadmap' })).toBeVisible();
		await page.getByRole('link', { name: 'Board for Roadmap' }).click();
		await expect(page).toHaveURL(/\/projects\/[^/]+\/board$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Roadmap board' })).toBeVisible();

		// four columns, seeded cards, and the seeded blocked item shows its reason
		await expect(page.getByTestId('board-column')).toHaveCount(4);
		await expect(col(page, 'todo')).toContainText('Draft the launch checklist');
		await expect(col(page, 'blocked').getByTestId('board-card-reason')).toContainText('Waiting for the API key');
		await expect(col(page, 'todo').getByTestId('board-card-assignee')).toHaveCount(1);

		// add an item to To do
		await col(page, 'todo').getByTestId('board-add-input').fill('Write the docs');
		await page.keyboard.press('Enter');
		const card = col(page, 'todo').getByTestId('board-card').filter({ hasText: 'Write the docs' });
		await expect(card).toBeVisible();
		await expect(col(page, 'todo').getByTestId('board-column-count')).toHaveText('2');

		// move it to In progress with the Move menu
		await card.getByTestId('board-move').selectOption('in_progress');
		const moved = col(page, 'in_progress').getByTestId('board-card').filter({ hasText: 'Write the docs' });
		await expect(moved).toBeVisible();
		await expect(col(page, 'todo')).not.toContainText('Write the docs');

		// moving to Blocked asks for a reason; an empty one is refused and the card stays
		await moved.getByTestId('board-move').selectOption('blocked');
		await expect(page.getByTestId('board-reason-form')).toBeVisible();
		await page.getByTestId('board-reason-save').click();
		await expect(page.getByTestId('board-reason-error')).toContainText('blocking');
		await expect(col(page, 'in_progress')).toContainText('Write the docs');
		await page.getByTestId('board-reason-input').fill('Waiting on legal review');
		await page.getByTestId('board-reason-save').click();
		await expect(page.getByTestId('board-reason-form')).toHaveCount(0);
		const blocked = col(page, 'blocked').getByTestId('board-card').filter({ hasText: 'Write the docs' });
		await expect(blocked).toBeVisible();
		await expect(blocked.getByTestId('board-card-reason')).toContainText('Waiting on legal review');

		// drag and drop: the seeded To do card goes to Done
		const seeded = col(page, 'todo').getByTestId('board-card').filter({ hasText: 'Draft the launch checklist' });
		await seeded.dragTo(col(page, 'done'));
		await expect(col(page, 'done').getByTestId('board-card').filter({ hasText: 'Draft the launch checklist' })).toBeVisible();

		// the Inbox (the Activity page) lists both blocked items with their reasons
		await nav(page).getByRole('link', { name: /Inbox/ }).click();
		await expect(page).toHaveURL(/\/activity$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Inbox' })).toBeVisible();
		const inbox = page.getByTestId('inbox-blocked');
		await expect(inbox.getByTestId('inbox-item')).toHaveCount(2);
		await expect(inbox).toContainText('Write the docs');
		await expect(inbox).toContainText('Waiting on legal review');
		await expect(page.getByTestId('inbox-results')).toContainText('Overnight PRs');
		// the old Activity parts are still there
		await expect(page.getByTestId('activity-results')).toBeVisible();

		// failed runs: repeats of one chat are one row with a count; blocked items cannot be dismissed
		const failed = page.getByTestId('inbox-failed');
		await expect(failed.getByTestId('inbox-item')).toHaveCount(2);
		await expect(failed.getByTestId('inbox-repeat')).toHaveText('failed 2 times');
		await expect(inbox.getByTestId('inbox-dismiss')).toHaveCount(0);
		// dismissing one row removes it (and the runs collapsed in it)
		await failed.getByRole('button', { name: 'Dismiss Nightly sync' }).click();
		await expect(failed.getByTestId('inbox-item')).toHaveCount(1);
		await expect(failed).toContainText('Weekly report');
		// a routine result can be dismissed too
		await page.getByTestId('inbox-results').getByRole('button', { name: 'Dismiss Overnight PRs' }).click();
		await expect(page.getByTestId('inbox-results')).toHaveCount(0);
		// "Dismiss all failed" empties the section
		await failed.getByTestId('inbox-dismiss-all').click();
		await expect(page.getByTestId('inbox-failed')).toHaveCount(0);
		await expect(inbox.getByTestId('inbox-item')).toHaveCount(2);

		// unblocking from the Inbox clears the row
		await inbox.getByRole('button', { name: 'Unblock Write the docs' }).click();
		await expect(inbox.getByTestId('inbox-item')).toHaveCount(1);

		// the move survives a reload (the board reloads from the hub)
		await page.goto('/projects');
		await page.getByRole('link', { name: 'Board for Roadmap' }).click();
		await expect(col(page, 'in_progress')).toContainText('Write the docs');
		await ctx.close();
	});

	test('work log renders grouped by day with origin chips', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'worklog@example.com');
		await page.goto('/dev/board?bot=bot_scout');
		const log = page.getByTestId('worklog');
		await expect(log.getByTestId('worklog-entry').first()).toBeVisible();
		await expect(log.getByTestId('worklog-day').first()).toContainText('Today');
		await expect(log.getByTestId('worklog-day').nth(1)).toContainText('Yesterday');
		await expect(log.getByTestId('worklog-origin').filter({ hasText: 'Routine' })).toBeVisible();
		await expect(log.locator('[data-kind="board"]')).toBeVisible();
		await ctx.close();
	});

	test('the brief card shows its sections, then a quiet day', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'brief@example.com');
		await nav(page).getByRole('link', { name: /Inbox/ }).click();
		// nothing is blocked yet on a fresh account (no board opened): only "what happened"
		const brief = page.getByTestId('inbox-brief').getByTestId('brief-card');
		await expect(brief).toHaveAttribute('data-quiet', 'false');
		await expect(brief.locator('[data-section="happened"]')).toContainText('Summarised your inbox');

		// open a board so an item is blocked, then the brief lists it under Blocked
		await page.goto('/dev/board?bot=bot_main&board=bot_main');
		await expect(page.getByTestId('board-tab').getByTestId('board-card').first()).toBeVisible();
		// the brief was fetched while the board was still being seeded: load the page again
		await page.goto('/dev/board?bot=bot_main&board=bot_main');
		await expect(page.getByTestId('brief-card').locator('[data-section="blocked"]')).toContainText('Waiting for the API key');

		// a quiet day: one calm line, no sections
		await page.evaluate(() => (window as unknown as { __synusBoardMock: { setBriefQuiet(v: boolean): void } }).__synusBoardMock.setBriefQuiet(true));
		await page.goto('/dev/board?bot=bot_main');
		await expect(page.getByTestId('brief-card')).toHaveAttribute('data-quiet', 'true');
		await expect(page.getByTestId('brief-quiet')).toBeVisible();
		await expect(page.getByTestId('brief-section')).toHaveCount(0);

		// the brief settings save on change
		await page.getByRole('switch', { name: 'Send a daily brief' }).click();
		await expect(page.getByTestId('brief-saved')).toBeVisible();
		await expect(page.getByTestId('brief-time')).toBeEnabled();
		await ctx.close();
	});
});
