import { test, expect, type Page } from '@playwright/test';

// U18: the Scheduled page manages jobs on the server through the agent's jobs API (mock hub).

type Hooks = {
	__synusMock: { nodes(): { id: string; status: string }[]; setNodeStatus(id: string, s: string): void };
};

async function openScheduled(page: Page) {
	await page.goto('/scheduled');
	await expect(page.getByRole('heading', { level: 1, name: 'Server jobs (legacy)' })).toBeVisible();
	await expect(page.getByTestId('job-row').first()).toBeVisible();
}
const row = (page: Page, name: string) => page.getByTestId('job-row').filter({ hasText: name });

test('schedule CRUD: create, validate, edit, pause/resume, run now with history, delete', async ({ page }) => {
	await openScheduled(page);
	await expect(page.getByTestId('job-row')).toHaveCount(2);
	await expect(row(page, 'Weekly dependency update check')).toContainText('Paused');

	// create, with validation first
	await page.getByRole('button', { name: 'New schedule', exact: true }).click();
	const dlg = page.getByRole('dialog');
	await dlg.getByLabel('Name').fill('Disk report');
	await dlg.getByLabel('When').fill('whenever');
	await dlg.getByLabel('What should the agent do?').fill('Report free disk space.');
	await dlg.getByRole('button', { name: 'Create' }).click();
	await expect(dlg.getByRole('alert')).toContainText('cron expression');
	await dlg.getByLabel('Preset').selectOption({ label: 'Weekdays at 9:00' });
	await expect(dlg.getByLabel('When')).toHaveValue('0 9 * * 1-5');
	await dlg.getByRole('button', { name: 'Create' }).click();
	await expect(page.getByText('Schedule created.')).toBeVisible();
	await expect(page.getByRole('dialog')).toHaveCount(0);
	await expect(page.getByTestId('job-row')).toHaveCount(3);
	await expect(row(page, 'Disk report')).toContainText('0 9 * * 1-5');

	// edit
	await page.getByRole('button', { name: 'Edit Disk report' }).click();
	await expect(dlg.getByLabel('When')).toHaveValue('0 9 * * 1-5');
	await dlg.getByLabel('Name').fill('Disk space report');
	await dlg.getByLabel('When').fill('every 2h');
	await dlg.getByRole('button', { name: 'Save' }).click();
	await expect(page.getByText('Schedule saved.')).toBeVisible();
	await expect(row(page, 'Disk space report')).toContainText('every 2h');

	// pause / resume
	const sw = row(page, 'Disk space report').getByRole('switch');
	await expect(sw).toHaveAttribute('aria-checked', 'true');
	await sw.click();
	await expect(sw).toHaveAttribute('aria-checked', 'false');
	await expect(row(page, 'Disk space report')).toContainText('Paused');
	await sw.click();
	await expect(sw).toHaveAttribute('aria-checked', 'true');

	// run now + history
	await page.getByRole('button', { name: 'History of Disk space report' }).click();
	await expect(row(page, 'Disk space report').getByTestId('job-history')).toContainText('Not run yet.');
	await page.getByRole('button', { name: 'Run Disk space report now' }).click();
	await expect(page.getByText('Started “Disk space report”.')).toBeVisible();
	await expect(row(page, 'Disk space report').getByTestId('job-run')).toHaveCount(1);
	await expect(row(page, 'Disk space report').getByTestId('job-last')).toContainText('ok');

	// seeded job shows a failed past run
	await page.getByRole('button', { name: 'History of Nightly backup of ~/synus/projects' }).click();
	const hist = row(page, 'Nightly backup').getByTestId('job-run');
	await expect(hist).toHaveCount(2);
	await expect(hist.nth(1)).toHaveAttribute('data-status', 'error');
	await expect(hist.nth(1)).toContainText('Disk full on /home');

	// survives a reload (state is on the server)
	await page.reload();
	await expect(row(page, 'Disk space report')).toBeVisible();

	// delete
	await page.getByRole('button', { name: 'Delete Disk space report' }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
	await expect(page.getByText('Deleted “Disk space report”.')).toBeVisible();
	await expect(page.getByTestId('job-row')).toHaveCount(2);
});

test('an offline server shows the last known schedules read-only', async ({ page }) => {
	await openScheduled(page);
	const id = await page.evaluate(() => (window as unknown as Hooks).__synusMock.nodes().find((n) => n.status === 'online')!.id);
	await page.evaluate((nid) => (window as unknown as Hooks).__synusMock.setNodeStatus(nid, 'offline'), id);
	const sec = page.locator(`[data-testid=schedule-server][data-node="${id}"]`);
	await expect(sec).toContainText('This server is offline');
	await expect(sec.getByTestId('job-row')).toHaveCount(0);
	await expect(sec).toContainText('0 2 * * *');
	await expect(page.getByRole('button', { name: 'New schedule', exact: true })).toHaveCount(0);
});
