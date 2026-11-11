import { test, expect } from '@playwright/test';

test('team-mode task shows steps, 2 subagents, an approval; approve -> done', async ({ page }) => {
	await page.goto('/chat');
	await expect(page.getByRole('heading', { level: 1 })).toContainText('Nova');

	await page.getByRole('radio', { name: /team/i }).click();
	await expect(page.getByRole('radio', { name: /team/i })).toHaveAttribute('aria-checked', 'true');

	await page.getByLabel('Message').fill('Create a mobile game inspired by Tetris');
	await page.getByRole('button', { name: 'Send' }).click();

	await expect(page).toHaveURL(/\/chat\/[^/]+$/);
	await expect(page.getByText('Create a mobile game inspired by Tetris').first()).toBeVisible();

	// steps stream in
	await expect(page.getByText('Reading your request and planning the work').first()).toBeVisible({ timeout: 30_000 });
	await expect(page.getByText('Creating the project folder').first()).toBeVisible();

	// exactly two subagents in team mode
	const subs = page.locator('button[aria-expanded]').filter({ hasText: 'Subagent' });
	await expect(subs).toHaveCount(2, { timeout: 30_000 });
	await expect(subs.nth(0)).toContainText('Game engine');
	await expect(subs.nth(1)).toContainText('Mobile UI');

	// approval gate: task waits for the user
	await expect(page.getByText('Needs your approval')).toBeVisible({ timeout: 60_000 });
	await expect(page.getByText('Publish the game on your server with nginx')).toBeVisible();
	await expect(page.getByText('sudo nginx -s reload')).toBeVisible();
	await expect(page.getByText('Waiting for you').first()).toBeVisible();

	// the sidebar Activity badge reflects the waiting task
	await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: /Activity/ })).toContainText('1');
	await page.getByRole('button', { name: 'Approve' }).click();
	await expect(page.getByText('Approved', { exact: true })).toBeVisible();
	await expect(page.getByRole('button', { name: 'Approve' })).toHaveCount(0);

	// finishes: publish step, final streamed reply, collapsed "Thought for"
	await expect(page.getByText('Publishing with nginx').first()).toBeVisible({ timeout: 30_000 });
	await expect(page.getByText(/It's live on your server/)).toBeVisible({ timeout: 60_000 });
	await expect(page.getByText(/Thought for/).first()).toBeVisible();
	await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0);
	// markdown rendered (bold heading + code block), not raw
	await expect(page.locator('strong', { hasText: "What's in it" })).toBeVisible();
	await expect(page.locator('.md-codeblock')).toBeVisible();
});
