// Fleet page (GET /api/fleet): server cards and the task list. The mock sends capacity null for the
// offline server (as the hub does for offline servers and older links) and some quick chats with
// project_id "" — the page must render both without crashing.
import { test, expect } from '@playwright/test';

test('fleet page copes with an offline server (capacity null) and empty project ids', async ({ page }) => {
	const errors: string[] = [];
	page.on('pageerror', (e) => errors.push(e.message));
	await page.goto('/fleet');
	const cards = page.getByTestId('fleet-server');
	await expect(cards).toHaveCount(6);
	const offline = cards.filter({ hasText: 'fjord' });
	await expect(offline).toContainText('Offline');
	await expect(offline.locator('[role=meter]')).toHaveAttribute('aria-valuetext', 'Offline');
	await expect(cards.filter({ hasText: 'atlas' })).toContainText(/\d+\/24 runs/);
	// grouping by project puts "" and null project ids together under Quick chats
	await page.getByRole('button', { name: 'Project', exact: true }).click();
	await expect(page.getByText('Quick chats').first()).toBeVisible();
	expect(errors).toEqual([]);
});
