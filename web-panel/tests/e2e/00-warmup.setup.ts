import { test, expect } from '@playwright/test';

// A cold Vite dev server compiles each route's modules on its first load, which can take minutes on a
// slow machine. Visit the main screens once (with a throwaway account) before the real specs start
// their 20 s clocks.
test('warm up the dev server', async ({ page }) => {
	test.setTimeout(900_000);
	const slow = { timeout: 300_000 };
	await page.goto('/login', slow);
	await expect(page.getByRole('heading', { name: 'Welcome back' })).toBeVisible(slow);
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Warmup');
	await page.getByLabel('Email').fill(`warmup-${Date.now()}@example.com`);
	await page.getByLabel('Password').fill('warmup-password-1');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/, slow);
	await expect(page.getByRole('textbox', { name: 'Message' })).toBeVisible(slow);
	for (const path of ['/onboarding', '/templates', '/settings/connectors', '/chat/new']) {
		await page.goto(path, slow);
		await page.waitForLoadState('networkidle', slow).catch(() => {});
	}
});
