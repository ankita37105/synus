import { test, expect } from '@playwright/test';
import { showAllSteps, openComposerOptions } from './helpers';

test('subagent task shows steps, 2 subagents, an approval; approve -> done', async ({ page }) => {
	await page.goto('/chat/new');
	await expect(page.getByRole('heading', { level: 1 })).toContainText('Nova');

	// Team is no longer a composer choice: subagents start on their own. Deep asks before publishing.
	await openComposerOptions(page);
	await page.getByRole('radio', { name: 'Deep' }).click();

	await page.getByLabel('Message').fill('Create a mobile game inspired by Tetris');
	await page.getByRole('button', { name: 'Send' }).click();

	await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
	await expect(page.getByText('Create a mobile game inspired by Tetris').first()).toBeVisible();

	// steps stream in (the chat shows key findings by default; "All steps" lists every step)
	await showAllSteps(page);
	await expect(page.getByText('Reading your request and planning the work').first()).toBeVisible({ timeout: 30_000 });

	// exactly two subagents in team mode
	const subs = page.getByTestId('task-agents').getByTestId('agent-pill');
	await expect(subs).toHaveCount(2, { timeout: 30_000 });
	// helpers are named "Agent 1", "Agent 2" in spawn order (their goals show in the agent panel)
	await expect(subs.nth(0)).toHaveAttribute('data-agent-id', 'a1');
	await expect(subs.nth(1)).toHaveAttribute('data-agent-id', 'a2');
	await expect(subs.nth(0)).toContainText('Agent 1');

	// approval gate: task waits for the user
	await expect(page.getByText('Needs your approval')).toBeVisible({ timeout: 60_000 });
	await expect(page.getByText('Publish the game on your server with nginx')).toBeVisible();
	await expect(page.getByText('sudo nginx -s reload')).toBeVisible();
	await expect(page.getByText('Waiting for you').first()).toBeVisible();

	// the account menu's Inbox item shows the waiting count
	await page.getByTestId('user-menu').click();
	await expect(page.getByTestId('user-menu-inbox')).toContainText('1');
	await page.keyboard.press('Escape');
	await page.getByRole('button', { name: 'Allow once' }).click();
	await expect(page.getByText('Approved', { exact: true })).toBeVisible();
	await expect(page.getByRole('button', { name: 'Allow once' })).toHaveCount(0);

	// finishes: publish step, final streamed reply, collapsed "Thought for"
	// (the ~1.6 s "Publishing with nginx" step is transient; assert on the final task state instead)
	await expect(page.getByText(/It's live on your server/)).toBeVisible({ timeout: 60_000 });
	await expect(page.getByText(/Thought for/).first()).toBeVisible();
	await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0, { timeout: 30_000 });
	// markdown rendered (bold heading + code block), not raw
	await expect(page.locator('strong', { hasText: "What's in it" })).toBeVisible();
	await expect(page.locator('.md-codeblock')).toBeVisible();
});
