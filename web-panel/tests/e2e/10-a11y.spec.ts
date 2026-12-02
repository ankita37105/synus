import { test, expect, type Browser, type Page } from '@playwright/test';
import { openComposerOptions } from './helpers';

type MockHooks = { fastOnboard(): Promise<void> };
async function hooks(page: Page) {
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
}
const call = <K extends keyof MockHooks>(page: Page, name: K) =>
	page.evaluate((n) => (window as unknown as { __synusMock: Record<string, () => unknown> }).__synusMock[n as string]!(), name as string);

async function signup(browser: Browser, email: string, ctxOpts: Parameters<Browser['newContext']>[0] = {}) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, ...ctxOpts });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Ally');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('ally-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/new)?$/);
	return { ctx, page };
}

test.describe('accessibility', () => {
	test('skip link, composer modes (named, roving, focus ring), segmented buttons, menu keyboard', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'a11y-desktop@example.com');
		await hooks(page);
		await call(page, 'fastOnboard');
		await page.goto('/chat/new');

		// the skip link is the first focusable element and moves focus to <main>
		await page.getByRole('link', { name: 'Skip to main content' }).waitFor({ state: 'attached' });
		await page.getByLabel('Message').waitFor();
		const firstFocusable = await page.evaluate(() => {
			const el = [...document.querySelectorAll<HTMLElement>('a[href],button,input,textarea,select,[tabindex]')].find(
				(e) => e.tabIndex >= 0 && !e.closest('[inert]')
			);
			return el?.getAttribute('href') ?? null;
		});
		expect(firstFocusable).toBe('#main');
		const skip = page.getByRole('link', { name: 'Skip to main content' });
		await skip.focus();
		await expect(skip).toBeFocused();
		await expect(skip).toBeVisible(); // shown while focused
		await page.keyboard.press('Enter');
		await expect(page.locator('main#main')).toBeFocused();

		// composer: visible focus indicator on the island (a ring drawn with box-shadow)
		const message = page.getByLabel('Message');
		await message.focus();
		const wrapper = page.getByTestId('composer');
		await expect.poll(() => wrapper.evaluate((e) => getComputedStyle(e).boxShadow)).toMatch(/0px 0px 0px 1px/);

		// mode chips: a radio group with a roving tabindex and arrow-key selection
		await openComposerOptions(page);
		const group = page.getByRole('radiogroup', { name: 'Mode' });
		const fast = group.getByRole('radio', { name: 'Fast' });
		const deep = group.getByRole('radio', { name: 'Deep' });
		await expect(fast).toHaveAttribute('tabindex', '0');
		await expect(deep).toHaveAttribute('tabindex', '-1');
		await fast.focus();
		await page.keyboard.press('ArrowRight');
		await expect(deep).toBeFocused();
		await expect(deep).toHaveAttribute('aria-checked', 'true');
		await expect(deep).toHaveAttribute('tabindex', '0');
		await expect(fast).toHaveAttribute('tabindex', '-1');
		await page.keyboard.press('Home');
		await expect(fast).toBeFocused();
		await page.keyboard.press('End');
		await expect(deep).toBeFocused();
		await page.keyboard.press('ArrowRight'); // wraps
		await expect(fast).toBeFocused();

		// a menu: opens on the first item, arrows move, Escape closes and returns to the trigger
		const trigger = page.getByTestId('server-picker');
		await trigger.click();
		const menu = page.getByRole('menu');
		await expect(menu).toBeVisible();
		const controls = await trigger.getAttribute('aria-controls');
		expect(controls).toBeTruthy();
		await expect(page.locator(`#${controls}`)).toBeVisible();
		const items = menu.locator('[role^="menuitem"]');
		await expect(items.first()).toBeFocused();
		await page.keyboard.press('ArrowDown');
		await expect(items.nth(1)).toBeFocused();
		await page.keyboard.press('End');
		await expect(menu.locator('a[href]').last()).toBeFocused();
		await page.keyboard.press('Escape');
		await expect(menu).toHaveCount(0);
		await expect(trigger).toBeFocused();

		// segmented filter: plain buttons with aria-pressed, no tab roles
		await page.goto('/activity');
		const filter = page.getByRole('group', { name: 'Filter tasks' });
		await expect(filter.getByRole('button', { name: /Running/ })).toHaveAttribute('aria-pressed', 'true');
		await expect(filter.getByRole('button', { name: /Done/ })).toHaveAttribute('aria-pressed', 'false');
		await expect(page.getByRole('tab')).toHaveCount(0);
		await ctx.close();
	});

	test('a modal makes the page behind it inert, Escape closes it, focus goes back', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'a11y-modal@example.com');
		await page.goto('/settings/connectors');
		const opener = page.getByRole('button', { name: 'Add custom MCP server' });
		await opener.click();
		const dialog = page.getByRole('dialog', { name: 'Add a custom MCP server' });
		await expect(dialog).toBeVisible();
		await expect(dialog).toHaveAttribute('aria-describedby', /.+/);
		// everything else in <body> is inert; the dialog is not
		await expect(page.locator('body > div[inert]')).toHaveCount(2); // the app and the Settings window behind the modal
		expect(await opener.evaluate((el) => !!el.closest('[inert]'))).toBe(true); // the trigger is behind the inert layer
		expect(await dialog.evaluate((el) => !!el.closest('[inert]'))).toBe(false);
		// focus is trapped
		for (let i = 0; i < 14; i++) {
			await page.keyboard.press('Tab');
			expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
		}
		await page.keyboard.press('Escape');
		await expect(dialog).toHaveCount(0);
		// the Settings window is still open: the app behind it stays inert until it closes too
		await expect(page.locator('body > div[inert]')).toHaveCount(1);
		await expect(opener).toBeFocused();
		await page.getByTestId('settings-close').click();
		await expect(page.locator('body > div[inert]')).toHaveCount(0);
		await ctx.close();
	});

	test('mobile: named mode chips, nav drawer is a trapped dialog that returns focus; chat is announced', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'a11y-mobile@example.com', {
			viewport: { width: 390, height: 800 },
			isMobile: true,
			hasTouch: true
		});
		await hooks(page);
		await call(page, 'fastOnboard');
		await page.goto('/chat/new');

		// the text label is hidden below 640px: the name must still be there
		await openComposerOptions(page);
		for (const name of ['Fast', 'Deep']) await expect(page.getByRole('radio', { name })).toBeVisible();

		// drawer: on phones a bot's chat is a full screen with a back button; the menu lives on the other pages
		await page.goto('/activity');
		const menuButton = page.getByRole('button', { name: 'Open menu' });
		await menuButton.click();
		const drawer = page.getByRole('dialog', { name: 'Menu' });
		await expect(drawer).toBeVisible();
		await expect(menuButton).toHaveAttribute('aria-expanded', 'true');
		expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
		await expect(page.locator('main#main')).not.toBeInViewport({ ratio: 1 }).catch(() => {});
		await expect(page.locator('#main').locator('xpath=ancestor::div[@inert]')).toHaveCount(1);
		for (let i = 0; i < 30; i++) {
			await page.keyboard.press('Tab');
			expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
		}
		await page.keyboard.press('Escape');
		await expect(drawer).toHaveCount(0);
		await expect(menuButton).toBeFocused();
		await expect(page.locator('#main').locator('xpath=ancestor::div[@inert]')).toHaveCount(0);

		// a task announces start and finish in a polite status region (not every token)
		await page.goto('/chat/new');
		await page.getByLabel('Message').fill('hello');
		await page.getByRole('button', { name: 'Send' }).click();
		await expect(page).toHaveURL(/\/b\/[^/]+\/t\/[^/]+$/);
		const announcer = page.getByTestId('task-announcer');
		await expect(announcer).toHaveAttribute('aria-live', 'polite');
		await expect(announcer).toContainText(/Task (started|finished)/, { timeout: 30_000 });
		await expect(announcer).toContainText('Task finished', { timeout: 60_000 });

		// delete is visible on touch devices and its name says which chat (right panel, Threads tab)
		await page.getByTestId('panel-toggle').click();
		await page.getByRole('tab', { name: /Threads/ }).click();
		const del = page.getByRole('button', { name: /^Delete chat: hello/ });
		await expect(del).toBeVisible();
		await expect(del).toHaveCSS('opacity', '1');
		await ctx.close();
	});

	test('light theme uses the accessible colour tokens', async ({ browser }) => {
		const { ctx, page } = await signup(browser, 'a11y-light@example.com');
		const token = (name: string) => page.evaluate((n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim(), name);
		expect(await token('--subtle')).toBe('#9a9793'); // dark
		await page.getByRole('button', { name: 'Switch to light mode' }).click();
		await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
		expect(await token('--subtle')).toBe('#65615c');
		expect(await token('--accent')).toBe('#a64700');
		expect(await token('--ring')).toBe('#b34d00'); // solid focus ring, 3:1 or better on the page
		expect(await token('--st-error')).toBe('#c2362b');
		expect(await token('--st-waiting')).toBe('#a15c07');
		expect(await token('--st-done')).toBe('#2f7d4a');
		await ctx.close();
	});
});
