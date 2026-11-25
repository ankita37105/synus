import { test, expect } from '@playwright/test';

const dialog = (page: import('@playwright/test').Page) => page.getByRole('dialog', { name: 'Settings' });
const title = (page: import('@playwright/test').Page) => page.getByTestId('settings-title');

test.describe('Settings overlay', () => {
	test('opens from the sidebar gear, shows General, Esc closes and focus returns', async ({ page }) => {
		await page.goto('/chat/new');
		const gear = page.getByTestId('settings-open');
		await gear.click();
		await expect(dialog(page)).toBeVisible();
		await expect(title(page)).toHaveText('General');
		await expect(page).toHaveURL(/\?settings=general$/);
		await expect(dialog(page)).toHaveAttribute('aria-modal', 'true');
		await page.keyboard.press('Escape');
		await expect(dialog(page)).toHaveCount(0);
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
		await expect(gear).toBeFocused();
	});

	test('Ctrl+, opens it', async ({ page }) => {
		await page.goto('/chat/new');
		await expect(page.getByLabel('Message')).toBeVisible();
		await page.keyboard.press('Control+Comma');
		await expect(dialog(page)).toBeVisible();
		await expect(title(page)).toHaveText('General');
	});

	test('deep link ?settings=servers opens on Servers; unknown falls back to General', async ({ page }) => {
		await page.goto('/chat?settings=servers');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=servers$/); // /chat lands on the default bot first
		await expect(dialog(page)).toBeVisible();
		await expect(title(page)).toHaveText('Servers');
		await expect(page.getByTestId('settings-nav-servers')).toHaveAttribute('aria-current', 'page');
		await page.goto('/chat?settings=nonsense');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=/); // /chat lands on the default bot first
		await expect(title(page)).toHaveText('General');
	});

	test('Back closes the overlay; switching sections does not add history', async ({ page }) => {
		await page.goto('/chat/new');
		await page.getByTestId('settings-open').click();
		await page.getByTestId('settings-nav-models').click();
		await expect(title(page)).toHaveText('Models');
		await expect(page.getByText('Group keys from several providers')).toBeVisible();
		await page.getByTestId('settings-nav-vault').click();
		await expect(title(page)).toHaveText('Vault');
		await expect(page).toHaveURL(/\?settings=vault$/);
		await page.goBack();
		await expect(dialog(page)).toHaveCount(0);
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	});

	test('closing a deep link keeps you on the page', async ({ page }) => {
		await page.goto('/chat?settings=permissions');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=permissions$/); // /chat lands on the default bot first
		await expect(title(page)).toHaveText('Permissions');
		await page.getByTestId('settings-close').click();
		await expect(dialog(page)).toHaveCount(0);
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	});

	test('old /settings/* routes redirect into the overlay', async ({ page }) => {
		await page.goto('/settings/models');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=models$/);
		await expect(title(page)).toHaveText('Models');
		await page.goto('/settings/env');
		await expect(page).toHaveURL(/settings=vault/);
		await expect(title(page)).toHaveText('Vault');
		await page.goto('/settings/account');
		await expect(title(page)).toHaveText('General');
		await page.goto('/settings');
		await expect(title(page)).toHaveText('General');
	});

	test('links to /settings/* open the window in place', async ({ page }) => {
		await page.goto('/chat/new');
		await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Connectors' }).click();
		await expect(title(page)).toHaveText('Connectors');
		await expect(page).toHaveURL(/\/b\/[^?]+\?settings=connectors$/);
	});

	test('phones: full-screen sheet, section list first, back arrow returns to the list', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await page.goto('/activity'); // a bot's screen has no phone header (its back button is "All bots")
		await page.getByRole('button', { name: 'Open menu' }).click();
		await page.getByRole('dialog', { name: 'Menu' }).getByTestId('settings-open').click();
		const dlg = dialog(page);
		await expect(dlg).toBeVisible();
		const box = await dlg.boundingBox();
		expect(box?.width).toBeGreaterThanOrEqual(388);
		expect(box?.height).toBeGreaterThanOrEqual(840);
		// list first: no pane title yet
		await expect(page.getByTestId('settings-nav-models')).toBeVisible();
		await expect(title(page)).toBeHidden();
		await page.getByTestId('settings-nav-models').click();
		await expect(title(page)).toHaveText('Models');
		await expect(page.getByTestId('settings-nav-vault')).toBeHidden();
		await page.getByRole('button', { name: 'Back to settings list' }).click();
		await expect(page.getByTestId('settings-nav-vault')).toBeVisible();
		await page.getByTestId('settings-nav-vault').click();
		await expect(title(page)).toHaveText('Vault');
	});
});
