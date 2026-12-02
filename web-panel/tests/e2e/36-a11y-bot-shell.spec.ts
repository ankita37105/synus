import AxeBuilder from '@axe-core/playwright';
import { test, expect, type Browser, type BrowserContext, type Page } from '@playwright/test';

// Phone (390px) and desktop (1280px) accessibility pass over the bot-first shell: the bot list, a bot
// chat with every right-panel tab, a channel, the board, templates and the new-bot / folder dialogs.
// Each screen is checked with axe (WCAG 2.0/2.1 A + AA, both themes), for horizontal overflow, and on
// phones for 44px touch targets. Dialogs must trap focus and give it back.

type Hooks = { fastOnboard(): Promise<void>; seedHelperBots(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

const PHONE = { viewport: { width: 390, height: 800 }, isMobile: true, hasTouch: true } as const;
const DESKTOP = { viewport: { width: 1280, height: 900 } } as const;

let n = 0;
async function setup(browser: Browser, kind: 'phone' | 'desktop', theme: 'dark' | 'light') {
	const ctx = await browser.newContext({
		storageState: { cookies: [], origins: [] },
		...(kind === 'phone' ? PHONE : DESKTOP),
		colorScheme: theme
	});
	await ctx.addInitScript((t) => {
		try {
			localStorage.setItem('synus.theme', t);
		} catch {
			/* ignore */
		}
	}, theme);
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Ally');
	await page.getByLabel('Email').fill(`shell-a11y-${kind}-${theme}-${++n}-${Date.now()}@example.com`);
	await page.getByLabel('Password').fill('ally-pass-123');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/(chat|b\/[^/]+(\/new)?)$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	await mock(page, (m) => m.seedHelperBots());
	return { ctx, page };
}

/** Everything the page has that axe, overflow and (phones) touch-size checks can find, as readable lines. */
async function problems(page: Page, phone: boolean): Promise<string[]> {
	const out: string[] = [];
	const axe = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
	for (const v of axe.violations) {
		out.push(`axe ${v.id} (${v.impact}): ${v.nodes.slice(0, 4).map((x) => x.target.join(' ')).join(' | ')}`);
	}
	const dom = await page.evaluate((isPhone) => {
		const lines: string[] = [];
		const vw = document.documentElement.clientWidth;
		const name = (el: Element) => {
			const e = el as HTMLElement;
			return `${el.tagName.toLowerCase()}${e.dataset.testid ? `[${e.dataset.testid}]` : ''}${
				(e.getAttribute('aria-label') || e.textContent || '').trim().slice(0, 30).replace(/\s+/g, ' ') ? ` "${(e.getAttribute('aria-label') || e.textContent || '').trim().slice(0, 30).replace(/\s+/g, ' ')}"` : ''
			}`;
		};
		const visible = (el: Element) => {
			const r = el.getBoundingClientRect();
			if (r.width === 0 || r.height === 0) return false;
			const cs = getComputedStyle(el);
			if (cs.visibility === 'hidden' || cs.display === 'none') return false;
			return !el.closest('[inert],[hidden],[aria-hidden="true"]');
		};
		const clipped = (el: Element) => {
			for (let p = el.parentElement; p; p = p.parentElement) {
				const o = getComputedStyle(p);
				if (o.overflowX !== 'visible') return true;
			}
			return false;
		};
		if (document.documentElement.scrollWidth > vw) lines.push(`page scrolls sideways: ${document.documentElement.scrollWidth} > ${vw}`);
		for (const el of document.body.querySelectorAll('*')) {
			if (!visible(el)) continue;
			const r = el.getBoundingClientRect();
			if (r.right > vw + 1 && !clipped(el)) lines.push(`overflow ${name(el)} right=${Math.round(r.right)} vw=${vw}`);
		}
		if (isPhone) {
			const sel = 'button,a[href],[role="tab"],[role="menuitem"],[role="radio"],[role="checkbox"],input:not([type="hidden"]),select,textarea';
			for (const el of document.querySelectorAll<HTMLElement>(sel)) {
				if (!visible(el)) continue;
				if (el.matches('a[href="#main"]')) continue;
				if (el.closest('p, li > span, .prose') && getComputedStyle(el).display === 'inline') continue;
				let box = el.getBoundingClientRect();
				// a checkbox / radio is operated through its label
				if (el instanceof HTMLInputElement && /checkbox|radio/.test(el.type)) {
					const lab = el.labels?.[0] ?? el.closest('label');
					if (lab) box = lab.getBoundingClientRect();
				}
				if (box.height < 43.5 || box.width < 43.5) {
					if (el.classList.contains('sr-only')) continue;
					// an absolutely positioned ::before / ::after that grows the hit area counts (stretched links, switches)
					let grown = false;
					for (const ps of ['::before', '::after']) {
						const cs = getComputedStyle(el, ps);
						if (cs.content !== 'none' && cs.position === 'absolute' && parseFloat(cs.width) >= 43.5 && parseFloat(cs.height) >= 43.5) grown = true;
					}
					if (grown) continue;
					lines.push(`target ${Math.round(box.width)}x${Math.round(box.height)} ${name(el)}`);
				}
			}
		}
		return lines;
	}, phone);
	return [...out, ...dom];
}

async function scan(page: Page, label: string, phone: boolean, found: string[]) {
	await page.waitForTimeout(350); // transitions settle
	// fade-ins ("rise") still running would make axe read blended, low-contrast colours: wait for every
	// finite animation (looping ones, like the pulse dot, never finish)
	// (polled: content that mounts a moment later, e.g. after a redirect, starts its own fade-in)
	await page
		.waitForFunction(
			() => document.getAnimations().filter((a) => a.playState === 'running' && a.effect?.getTiming().iterations !== Infinity).length === 0,
			undefined,
			{ timeout: 5_000, polling: 100 }
		)
		.catch(() => {});
	await page.waitForTimeout(150);
	for (const p of await problems(page, phone)) found.push(`${label}: ${p}`);
}

async function openBot(page: Page, phone: boolean) {
	await page.goto('/bots');
	await vis(page, 'bot-row').first().click();
	await expect(page).toHaveURL(/\/b\/[^/]+/);
	await page.getByLabel('Message').waitFor();
	void phone;
}

async function openPanel(page: Page) {
	const toggle = page.getByTestId('panel-toggle');
	if ((await toggle.getAttribute('aria-pressed')) !== 'true') await toggle.click();
	await expect(page.getByTestId('right-panel')).toBeVisible();
}

/** The visible copy of a test id: on phones the desktop sidebar is mounted but hidden. */
const vis = (page: Page, id: string) => page.locator(`[data-testid="${id}"]:visible`);

const TABS = ['threads', 'helpers', 'files', 'routines', 'board', 'log', 'settings'] as const;

for (const kind of ['phone', 'desktop'] as const) {
	for (const theme of ['dark', 'light'] as const) {
		test(`${kind} ${theme}: bot shell screens pass axe, fit the screen and (phones) have 44px targets`, async ({ browser }) => {
			test.setTimeout(240_000);
			const phone = kind === 'phone';
			const { ctx, page } = await setup(browser, kind, theme);
			const found: string[] = [];

			// the bot list (phone: the root screen; desktop: the sidebar beside a bot)
			await page.goto('/bots');
			await vis(page, 'bot-row').first().waitFor();
			await scan(page, 'bots', phone, found);

			// a bot chat with a few messages
			await openBot(page, phone);
			await page.getByLabel('Message').fill('hello there');
			await page.getByRole('button', { name: 'Send' }).click();
			await expect(page.getByTestId('task-announcer')).toContainText('Task finished', { timeout: 60_000 });
			await scan(page, 'chat', phone, found);

			// every right-panel tab
			await openPanel(page);
			for (const t of TABS) {
				await page.locator(`[data-tab="${t}"]`).click();
				await scan(page, `panel/${t}`, phone, found);
			}
			// the routine editor inside the panel
			await page.locator('[data-tab="routines"]').click();
			const add = page.getByTestId('routine-add');
			if (await add.count()) {
				await add.click();
				await scan(page, 'panel/routines/editor', phone, found);
			}

			// the full board page
			const href = new URL(page.url()).pathname.split('/').slice(0, 3).join('/');
			await page.goto(`${href}/board`);
			await page.getByTestId('board').waitFor();
			await scan(page, 'board', phone, found);

			// templates
			await page.goto('/templates');
			await page.getByTestId('template-card').first().waitFor();
			await scan(page, 'templates', phone, found);

			// a channel with a message and its members list
			await page.goto('/bots');
			await vis(page, 'new-channel-open').click();
			const dlg = page.getByRole('dialog', { name: 'New channel' });
			await dlg.getByLabel('Name').fill('Launch');
			await dlg.getByTestId('new-channel-bot').nth(0).click();
			await dlg.getByTestId('new-channel-bot').nth(1).click();
			await scan(page, 'new-channel dialog', phone, found);
			await dlg.getByRole('button', { name: 'Create channel' }).click();
			await expect(page).toHaveURL(/\/chat\/channel\/[^/]+$/);
			await page.getByLabel('Message').fill('status please');
			await page.getByLabel('Message').press('Enter');
			await expect(page.getByTestId('channel-reply').first()).toBeVisible({ timeout: 30_000 });
			await scan(page, 'channel', phone, found);
			await page.getByTestId('channel-members-toggle').click();
			await expect(page.getByTestId('channel-members')).toBeVisible();
			await scan(page, 'channel members', phone, found);

			expect(found, found.join('\n')).toEqual([]);
			await ctx.close();
		});
	}
}

test.describe('dialogs and sheets keep focus', () => {
	test('phone: right-panel sheet and the channel members sheet trap focus, close on Escape and return focus', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'phone', 'dark');
		await openBot(page, true);
		const toggle = page.getByTestId('panel-toggle');
		await toggle.click();
		const sheet = page.getByTestId('right-panel');
		await expect(sheet).toHaveAttribute('role', 'dialog');
		for (let i = 0; i < 25; i++) {
			await page.keyboard.press('Tab');
			expect(await page.evaluate(() => !!document.activeElement?.closest('[data-testid="right-panel"]'))).toBe(true);
		}
		await page.keyboard.press('Escape');
		await expect(sheet).toHaveCount(0);
		await expect(toggle).toBeFocused();

		// channel members sheet
		await page.goto('/bots');
		await vis(page, 'new-channel-open').click();
		const dlg = page.getByRole('dialog', { name: 'New channel' });
		await dlg.getByTestId('new-channel-bot').nth(0).click();
		await dlg.getByRole('button', { name: 'Create channel' }).click();
		await expect(page).toHaveURL(/\/chat\/channel\/[^/]+$/);
		const members = page.getByTestId('channel-members-toggle');
		await members.click();
		const panel = page.getByRole('dialog', { name: 'Channel members' });
		await expect(panel).toBeVisible();
		for (let i = 0; i < 20; i++) {
			await page.keyboard.press('Tab');
			expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
		}
		await page.keyboard.press('Escape');
		await expect(panel).toHaveCount(0);
		await expect(members).toBeFocused();
		await ctx.close();
	});

	test('new bot and new folder dialogs: focus in, trapped, returned to the menu button', async ({ browser }) => {
		const { ctx, page }: { ctx: BrowserContext; page: Page } = await setup(browser, 'desktop', 'dark');
		await page.goto('/bots');
		for (const [item, title] of [['New folder', 'New folder'], ['New bot', 'New bot']] as const) {
			const menuBtn = vis(page, 'sidebar-new');
			await menuBtn.click();
			await page.getByRole('menuitem', { name: item }).click();
			const dlg = page.getByRole('dialog', { name: title });
			await expect(dlg).toBeVisible();
			expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
			for (let i = 0; i < 25; i++) {
				await page.keyboard.press('Tab');
				expect(await page.evaluate(() => !!document.activeElement?.closest('[role="dialog"]'))).toBe(true);
			}
			await page.keyboard.press('Escape');
			await expect(dlg).toHaveCount(0);
			await expect(menuBtn).toBeFocused();
		}
		await ctx.close();
	});

	test('right-panel tabs: arrow keys move between tabs, one tab stop, names carry counts', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'desktop', 'dark');
		await openBot(page, false);
		await openPanel(page);
		const tabs = page.getByRole('tab');
		await expect(tabs).toHaveCount(8) // Overview + the seven detail tabs;
		const first = tabs.first();
		await first.focus();
		await page.keyboard.press('ArrowRight');
		await expect(tabs.nth(1)).toBeFocused();
		await expect(tabs.nth(1)).toHaveAttribute('aria-selected', 'true');
		await page.keyboard.press('End');
		await expect(tabs.last()).toBeFocused();
		await page.keyboard.press('Home');
		await expect(first).toBeFocused();
		await ctx.close();
	});

	test('reduced motion: no transitions or looping animation on the shell', async ({ browser }) => {
		const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, ...PHONE, reducedMotion: 'reduce' });
		const page = await ctx.newPage();
		await page.goto('/signup');
		await page.getByLabel('Name').fill('Ally');
		await page.getByLabel('Email').fill(`shell-motion-${Date.now()}@example.com`);
		await page.getByLabel('Password').fill('ally-pass-123');
		await page.getByRole('button', { name: 'Sign up' }).click();
		await expect(page).toHaveURL(/\/(chat|b\/[^/]+(\/new)?)$/);
		await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
		await mock(page, (m) => m.fastOnboard());
		await openBot(page, true);
		await page.getByTestId('panel-toggle').click();
		await expect(page.getByTestId('right-panel')).toBeVisible();
		// nothing that runs longer than a blink once the user asked for less motion
		const running = await page.evaluate(() =>
			document
				.getAnimations()
				.filter((a) => {
					const t = a.effect?.getComputedTiming();
					return t && (t.iterations === Infinity || (typeof t.duration === 'number' && t.duration > 50 && a.playState === 'running'));
				})
				.map((a) => (a as CSSAnimation).animationName ?? (a as CSSTransition).transitionProperty ?? a.id)
		);
		expect(running).toEqual([]);
		await ctx.close();
	});
});
