import { test, expect } from '@playwright/test';
import { ENV_PASSWORD, ENV_USER, API_KEY, expectNoSecretsInStorage } from './helpers';

// The env vault became the Private Vault (/api/pvault/*, client-side keys) and the mock hub has no
// pvault routes yet (GET /api/pvault/state -> 'No route'), so this flow cannot run against the mock.
// Pre-existing since the vault rewrite; re-enable once mock/pvault.ts exists.
test.fixme('env vault: add a login, inputs are cleared, plaintext never reaches browser storage', async ({ page }) => {
	await page.goto('/settings/env');
	await expect(page.getByRole('heading', { name: 'Website logins' })).toBeVisible();
	await expect(page.getByText('No logins yet')).toBeVisible();

	const website = page.getByLabel('Website');
	const user = page.getByLabel('Username');
	const pass = page.getByLabel('Password');
	await website.fill('https://github.com');
	await page.getByLabel('Label').fill('GitHub e2e');
	await user.fill(ENV_USER);
	await pass.fill(ENV_PASSWORD);
	await page.getByLabel('Extra (optional)').fill('backup-code-e2e-0042');

	// validation: password required
	await pass.fill('');
	await page.getByRole('button', { name: 'Encrypt and save login' }).click();
	await expect(page.getByRole('alert')).toContainText('Enter the username and password');
	await user.fill(ENV_USER);
	await pass.fill(ENV_PASSWORD);

	await page.getByRole('button', { name: 'Encrypt and save login' }).click();
	await expect(page.getByText('Login saved and locked to your server.')).toBeVisible();

	// secret inputs are cleared
	await expect(user).toHaveValue('');
	await expect(pass).toHaveValue('');
	await expect(page.getByLabel('Extra (optional)')).toHaveValue('');

	// the listing shows the label and site, never a value
	const row = page.locator('li', { hasText: 'GitHub e2e' });
	await expect(row).toBeVisible();
	await expect(row).toContainText('github.com');
	await expect(page.locator('body')).not.toContainText(ENV_PASSWORD);
	await expect(page.locator('body')).not.toContainText(ENV_USER);
	// no input anywhere on the page still holds it
	for (const v of await page.locator('input, textarea').evaluateAll((els) => els.map((e) => (e as HTMLInputElement).value)))
		expect(v).not.toContain(ENV_PASSWORD);

	// wait for the node ack, then check the persisted state
	await expect(row).toContainText('E2E VPS');
	await expectNoSecretsInStorage(page, [ENV_PASSWORD, ENV_USER, 'backup-code-e2e-0042', API_KEY]);

	// survives reload (label from server) and still no plaintext anywhere
	await page.reload();
	await expect(page.locator('li', { hasText: 'GitHub e2e' })).toBeVisible();
	await expectNoSecretsInStorage(page, [ENV_PASSWORD, ENV_USER, API_KEY]);
});
