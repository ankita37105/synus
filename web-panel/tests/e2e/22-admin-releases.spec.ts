import { test, expect } from '@playwright/test';

// Admin > Releases (mock hub). The first account in the mock is an admin.
test('releases: list, roll back, pin, unpin', async ({ page }) => {
	await page.goto('/admin');
	const section = page.locator('section[aria-labelledby="admin-releases"]');
	await expect(section.getByRole('heading', { name: 'Releases' })).toBeVisible();
	const rows = section.getByTestId('release-row');
	await expect(rows).toHaveCount(3);
	const first = rows.nth(0);
	await expect(first).toContainText('Agent 0.1.2');
	await expect(first).toContainText('Latest');
	await expect(first).toContainText('Current');
	await expect(first).not.toContainText('Pinned');
	await expect(rows.nth(2)).toContainText('1 server on this agent version');

	// roll back: the dialog explains every server moves when idle; cancel keeps things as is
	await section.getByRole('button', { name: 'Roll back to previous' }).click();
	const dlg = page.getByRole('dialog');
	await expect(dlg).toContainText('Every server will move to 0.1.1 when it is idle');
	await dlg.getByRole('button', { name: 'Cancel' }).click();
	await expect(first).toContainText('Current');

	await section.getByRole('button', { name: 'Roll back to previous' }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Roll back' }).click();
	await expect(rows.nth(1)).toContainText('Current');
	await expect(rows.nth(1)).toContainText('Pinned');
	await expect(first).not.toContainText('Current');

	// pin the oldest release
	await section.getByRole('button', { name: 'Pin 0.1.0' }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Pin release' }).click();
	await expect(rows.nth(2)).toContainText('Pinned');
	// nothing older than the oldest to roll back to
	await expect(section.getByRole('button', { name: 'Roll back to previous' })).toBeDisabled();

	// unpin: back to the latest
	await section.getByRole('button', { name: 'Unpin' }).click();
	await expect(first).toContainText('Current');
	await expect(section.getByRole('button', { name: 'Unpin' })).toHaveCount(0);
});
