import { test, expect } from '@playwright/test';

test('theme toggle flips data-theme, persists across reload', async ({ page }) => {
	await page.goto('/chat/new');
	const html = page.locator('html');
	await expect(page.getByLabel('Message')).toBeVisible();
	const initial = (await html.getAttribute('data-theme')) === 'light' ? 'light' : 'dark';
	const other = initial === 'dark' ? 'light' : 'dark';

	await page.getByRole('button', { name: new RegExp(`Switch to ${other} mode`, 'i') }).click();
	await expect(html).toHaveAttribute('data-theme', other);
	expect(await page.evaluate(() => localStorage.getItem('synus.theme'))).toBe(other);

	await page.reload();
	await expect(html).toHaveAttribute('data-theme', other);

	await page.getByRole('button', { name: new RegExp(`Switch to ${initial} mode`, 'i') }).click();
	await expect(html).toHaveAttribute('data-theme', initial);
});

test.describe('first visit follows the OS theme', () => {
	test.use({ colorScheme: 'light' });

	test('light OS gives light theme, nothing saved until a toggle', async ({ page }) => {
		await page.goto('/chat/new');
		await page.evaluate(() => localStorage.removeItem('synus.theme'));
		await page.reload();
		const html = page.locator('html');
		await expect(page.getByLabel('Message')).toBeVisible();
		await expect(html).toHaveAttribute('data-theme', 'light');
		await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#f9f8f7');
		expect(await page.evaluate(() => localStorage.getItem('synus.theme'))).toBeNull();
	});
});

test.describe('mobile (390px)', () => {
	test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

	test('sidebar is a drawer: hidden by default, opens, navigates, closes', async ({ page }) => {
		// bot chats are pushed full screen with a back button; other pages keep the drawer
		await page.goto('/activity');

		const nav = page.getByRole('navigation', { name: 'Main' });
		await expect(nav).toBeHidden();
		// no horizontal overflow at 390px
		expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

		await page.getByRole('button', { name: 'Open menu' }).click();
		await expect(nav).toBeVisible();
		await expect(page.getByRole('button', { name: 'Close menu' })).toBeVisible();
		const box = await nav.boundingBox();
		expect(box!.x + box!.width).toBeLessThanOrEqual(390);

		// backdrop closes it
		await page.getByRole('button', { name: 'Close menu' }).click({ position: { x: 380, y: 400 } });
		await expect(nav).toBeHidden();

		// Escape closes it
		await page.getByRole('button', { name: 'Open menu' }).click();
		await expect(nav).toBeVisible();
		await page.keyboard.press('Escape');
		await expect(nav).toBeHidden();

		// choosing a destination navigates and closes the drawer
		await page.getByRole('button', { name: 'Open menu' }).click();
		await page.getByRole('dialog', { name: 'Menu' }).getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Servers' }).click();
		await expect(page).toHaveURL(/\/servers$/);
		await expect(nav).toBeHidden();
	});
});
