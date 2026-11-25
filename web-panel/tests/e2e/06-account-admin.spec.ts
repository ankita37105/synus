import { test, expect, type Browser, type Page } from '@playwright/test';
import { API_KEY } from './helpers';

const MOCK_URL = '/src/lib/api/mock.ts';
type MockHooks = {
	addSession(ua: string): Promise<void>;
	addUser(email: string, name: string): Promise<void>;
	setAdmin(email: string, flag: boolean): void;
	fastOnboard(): Promise<void>;
};
async function hooks(page: Page) {
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
}
const call = <K extends keyof MockHooks>(page: Page, name: K, ...args: Parameters<MockHooks[K]>) =>
	page.evaluate(
		([n, a]) => (window as unknown as { __synusMock: Record<string, (...x: unknown[]) => unknown> }).__synusMock[n as string]!(...(a as unknown[])),
		[name, args] as const
	);

/** A fresh browser context with a signed-up, fast-onboarded, NON-admin user. */
async function newUser(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Plain User');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('plain-user-pass-1');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	await hooks(page);
	await call(page, 'fastOnboard');
	await call(page, 'setAdmin', email, false); // first account in a fresh mock is an admin
	await page.goto('/chat/new');
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	return { ctx, page };
}

test.describe('Settings > Account', () => {
	test('change password: validation, success, other sessions revoked', async ({ page }) => {
		await page.goto('/settings/account');
		await expect(page.getByRole('heading', { name: 'Password' })).toBeVisible();
		await hooks(page);
		await call(page, 'addSession', 'Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0');
		await page.reload();

		// sessions live under Settings > Security
		await page.getByTestId('settings-nav-security').click();
		const rows = page.getByTestId('session-row');
		await expect(rows).toHaveCount(2);
		await expect(rows.first()).toContainText('This device');
		await expect(page.getByTestId('session-row').filter({ hasText: 'Firefox on Linux' })).toBeVisible();
		await page.getByTestId('settings-nav-general').click();

		const cur = page.getByLabel('Current password');
		const next = page.getByLabel('New password', { exact: true });
		const conf = page.getByLabel('Confirm new password');
		const submit = page.getByRole('button', { name: 'Change password' });

		await cur.fill('correct-horse-battery');
		await next.fill('short');
		await conf.fill('short');
		await submit.click();
		await expect(page.getByRole('alert')).toContainText('at least 8 characters');

		await next.fill('brand-new-pass-99');
		await conf.fill('does-not-match-99');
		await submit.click();
		await expect(page.getByRole('alert')).toContainText('don’t match');

		await cur.fill('wrong-current-pass');
		await next.fill('brand-new-pass-99');
		await conf.fill('brand-new-pass-99');
		await submit.click();
		await expect(page.getByRole('alert')).toContainText('current password is incorrect');
		await expect(cur).toHaveValue(''); // fields are always cleared after a submit

		await cur.fill('correct-horse-battery');
		await next.fill('brand-new-pass-99');
		await conf.fill('brand-new-pass-99');
		await submit.click();
		await expect(page.getByText(/Password changed\. 1 other session was signed out\./)).toBeVisible();
		await page.getByTestId('settings-nav-security').click();
		await expect(rows).toHaveCount(1); // the other device is gone, this one stays
		await page.getByTestId('settings-nav-general').click();

		// restore the original password for later specs
		await cur.fill('brand-new-pass-99');
		await next.fill('correct-horse-battery');
		await conf.fill('correct-horse-battery');
		await submit.click();
		await expect(page.getByText(/Password changed\./).last()).toBeVisible();
	});

	test('sessions: list and revoke another device', async ({ page }) => {
		await page.goto('/settings/security');
		await expect(page.getByRole('heading', { name: 'Active sessions' })).toBeVisible();
		await hooks(page);
		await call(page, 'addSession', 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15');
		await page.reload();
		const rows = page.getByTestId('session-row');
		await expect(rows).toHaveCount(2);
		const current = rows.filter({ hasText: 'This device' });
		await expect(current.getByRole('button', { name: /Revoke/ })).toHaveCount(0); // use Log out for this one
		await page.getByRole('button', { name: 'Revoke session on Safari on macOS' }).click();
		await expect(page.getByText('Session signed out.')).toBeVisible();
		await expect(rows).toHaveCount(1);
	});

	test('delete account: needs the password, then signs out and the account is gone', async ({ browser }) => {
		const { ctx, page } = await newUser(browser, 'delete-me@example.com');
		await page.goto('/settings/advanced');
		await page.getByRole('button', { name: 'Delete account…' }).click();
		const dlg = page.getByRole('dialog', { name: 'Delete your account?' });
		await dlg.getByRole('button', { name: 'Delete my account' }).click();
		await expect(dlg.getByRole('alert')).toContainText('Enter your password');
		await dlg.getByLabel('Type your password to confirm').fill('not-my-password');
		await dlg.getByRole('button', { name: 'Delete my account' }).click();
		await expect(dlg.getByRole('alert')).toContainText('password is incorrect');
		await dlg.getByLabel('Type your password to confirm').fill('plain-user-pass-1');
		await dlg.getByRole('button', { name: 'Delete my account' }).click();
		await expect(page).toHaveURL(/\/$/);
		await page.goto('/chat');
		await expect(page).toHaveURL(/\/login$/); // session is gone
		// the email no longer logs in
		await page.getByLabel('Email').fill('delete-me@example.com');
		await page.getByLabel('Password').fill('plain-user-pass-1');
		await page.getByRole('button', { name: 'Log in' }).click();
		await expect(page.getByRole('alert')).toContainText('incorrect');
		await ctx.close();
	});
});

test.describe('Announcements', () => {
	test('active announcements show as a dismissible banner, as plain text', async ({ page }) => {
		await page.goto('/admin');
		await expect(page.getByRole('heading', { name: 'Announcements' })).toBeVisible();

		const evil = '<img src=x onerror="window.__xss=1"> <b>not bold</b>';
		await page.getByLabel('Title').fill('Maintenance tonight');
		await page.getByLabel(/Message/).fill(evil);
		await page.getByRole('button', { name: 'Warning', exact: true }).click();
		await page.getByRole('button', { name: 'Publish' }).click();
		await expect(page.getByText('Announcement published.')).toBeVisible();

		const banner = page.getByTestId('announcement').filter({ hasText: 'Maintenance tonight' });
		await expect(banner).toBeVisible();
		await expect(banner).toContainText('<img src=x onerror="window.__xss=1"> <b>not bold</b>'); // literal text
		await expect(banner.locator('img, b')).toHaveCount(0);
		expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();

		// shows on other pages too, and dismissal sticks across reloads
		await page.goto('/chat/new');
		await expect(page.getByTestId('announcement').filter({ hasText: 'Maintenance tonight' })).toBeVisible();
		await page.getByRole('button', { name: 'Dismiss announcement: Maintenance tonight' }).click();
		await expect(page.getByTestId('announcement')).toHaveCount(0);
		await page.reload();
		await expect(page.getByLabel('Message')).toBeVisible();
		await expect(page.getByTestId('announcement')).toHaveCount(0);

		// an inactive announcement is not shown; a different one is (dismissal is per id)
		await page.goto('/admin');
		const row = page.getByTestId('announcement-row').filter({ hasText: 'Maintenance tonight' });
		await expect(row).toContainText('Active');
		await row.getByRole('button', { name: 'Deactivate Maintenance tonight' }).click();
		await expect(row).toContainText('Inactive');
		await page.getByLabel('Title').fill('New feature');
		await page.getByRole('button', { name: 'Publish' }).click();
		await expect(page.getByTestId('announcement').filter({ hasText: 'New feature' })).toBeVisible();
		await expect(page.getByTestId('announcement').filter({ hasText: 'Maintenance tonight' })).toHaveCount(0);

		// edit then delete both
		const feat = page.getByTestId('announcement-row').filter({ hasText: 'New feature' });
		await feat.getByRole('button', { name: 'Edit New feature' }).click();
		await page.getByLabel('Title').fill('New feature (renamed)');
		await page.getByRole('button', { name: 'Save changes' }).click();
		await expect(page.getByTestId('announcement-row').filter({ hasText: 'New feature (renamed)' })).toBeVisible();
		for (const t of ['New feature (renamed)', 'Maintenance tonight']) {
			await page.getByRole('button', { name: `Delete ${t}` }).click();
			await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
			await expect(page.getByTestId('announcement-row').filter({ hasText: t })).toHaveCount(0);
		}
		await expect(page.getByText('No announcements yet.')).toBeVisible();
	});
});

test.describe('Admin area', () => {
	test('admin: stats, user search, suspend / unsuspend; no secrets anywhere', async ({ page }) => {
		await page.goto('/chat/new');
		await expect(page.getByLabel('Message')).toBeVisible();
		await hooks(page);
		await call(page, 'addUser', 'victim@example.com', 'Victor Victim');
		await call(page, 'addUser', 'other@example.com', 'Olivia Other');

		await page.getByTestId('user-menu').click();
		await page.getByRole('menuitem', { name: 'Admin' }).click();
		await expect(page).toHaveURL(/\/admin$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Admin' })).toBeVisible();

		await expect(page.getByTestId('stat-users')).toContainText(/[3-9]/); // e2e + 2 seeded (+ anyone else)
		await expect(page.getByTestId('stat-servers')).toContainText('/');
		await expect(page.getByTestId('stat-suspended')).toContainText('0');
		await expect(page.getByTestId('stat-tasks')).toBeVisible();

		const table = page.getByRole('table', { name: 'Users' });
		await expect(table).toContainText('e2e@example.com');
		await expect(table.getByTestId('user-row').filter({ hasText: 'e2e@example.com' })).toContainText('Admin');
		// admins cannot be suspended from the UI
		await expect(table.getByTestId('user-row').filter({ hasText: 'e2e@example.com' }).getByRole('button')).toHaveCount(0);

		await page.getByLabel('Search users').fill('victim');
		await expect(table.getByTestId('user-row')).toHaveCount(1);
		await expect(table).toContainText('Victor Victim');
		await expect(table).not.toContainText('Olivia');

		await page.getByRole('button', { name: 'Suspend victim@example.com' }).click();
		const dlg = page.getByRole('dialog');
		await expect(dlg).toContainText('signed out everywhere');
		await dlg.getByRole('button', { name: 'Suspend' }).click();
		const row = table.getByTestId('user-row');
		await expect(row).toContainText('Suspended');
		await expect(page.getByTestId('stat-suspended')).toBeVisible();
		await page.reload();
		await expect(page.getByTestId('stat-suspended')).toContainText('1');
		await page.getByLabel('Search users').fill('victim');
		await expect(table.getByTestId('user-row')).toHaveCount(1); // wait for the debounced search
		await page.getByRole('button', { name: 'Unsuspend victim@example.com' }).click();
		await expect(table.getByTestId('user-row')).toContainText('Active');
		await expect(table.getByTestId('user-row')).not.toContainText('Suspended');

		// metadata only: nothing resembling a secret, ciphertext or token on the page
		const text = await page.locator('main').innerText();
		for (const bad of [API_KEY, 'sealed', 'pubkey', 'synus_session', 'password_hash', 'token_hash'])
			expect(text.toLowerCase(), bad).not.toContain(bad.toLowerCase());
	});

	test('non-admin: no sidebar entry and /admin redirects to /chat', async ({ browser }) => {
		const { ctx, page } = await newUser(browser, 'plain@example.com');
		await page.getByTestId('user-menu').click();
		await expect(page.getByRole('menuitem', { name: 'Servers' })).toBeVisible();
		await expect(page.getByRole('menuitem', { name: 'Admin' })).toHaveCount(0);
		await page.keyboard.press('Escape');
		await page.goto('/admin');
		await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
		await expect(page.getByRole('heading', { name: 'Admin' })).toHaveCount(0);
		// the hub also refuses: a direct admin API call as a non-admin is 403
		const res = await page.evaluate(async (url) => {
			const mod = await import(/* @vite-ignore */ url);
			const r = await mod.mockFetch('/api/admin/users', { method: 'GET', headers: {} });
			return r.status;
		}, MOCK_URL);
		expect(res).toBe(403);
		await ctx.close();
	});
});
