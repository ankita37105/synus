import { test, expect, type Browser, type Page } from '@playwright/test';

// Setup packs (synus.pack/v1) against the mock hub (src/lib/api/mock/templates.ts): the packs section of the
// gallery (bot-packs/*.json at the repo root), the install review (every folder, bot, routine and connector listed
// before anything is created), install with every routine OFF, a partly failed install, a pack file import and the
// onboarding starter row.

type Hooks = { fastOnboard(): Promise<void>; templates: { failPackAfter(n: number | null): void; packCount(): number } };
const mock = async <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) => {
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	return page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;
};

async function setup(browser: Browser, email: string, opts: { onboard?: boolean } = {}) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Pack');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('pack-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	if (opts.onboard !== false) await mock(page, (m) => m.fastOnboard());
	return { ctx, page };
}

// the sidebar lists each folder with a "New bot in <folder>" button and every bot as a link
const folderButton = (page: Page, name: string) => page.getByRole('button', { name: `New bot in ${name}` });

test.describe('setup packs', () => {
	test.setTimeout(180_000); // the first test in a cold dev server waits for Vite to bundle the app
	test('gallery shows the packs; the review lists everything before anything is created; install turns every routine off', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'pack-gallery@example.com');
		await page.goto('/templates');
		const section = page.getByTestId('pack-section');
		await expect(section.getByRole('heading', { name: 'Setup packs' })).toBeVisible();
		await expect(section.getByTestId('pack-card')).toHaveCount(2);
		await expect(section.getByTestId('pack-card').filter({ hasText: 'Founder ops' })).toBeVisible();

		// the search box filters packs too
		await page.getByTestId('template-search').fill('servers');
		await expect(section.getByTestId('pack-card')).toHaveCount(1);
		await expect(section.getByTestId('pack-card')).toContainText('Ops bot');
		await page.getByTestId('template-search').fill('');

		// review: folder, bots, routines OFF, connections, untrusted note. Nothing exists yet.
		await section.getByTestId('pack-card').filter({ hasText: 'Ops bot' }).getByTestId('pack-open').click();
		const review = page.getByTestId('pack-review');
		await expect(review).toBeVisible();
		await expect(review.getByTestId('pack-review-name')).toHaveText('Ops bot');
		await expect(review.getByTestId('pack-review-untrusted')).toContainText('Read this before adding');
		await expect(review.getByRole('region', { name: 'Folder Ops' })).toBeVisible();
		await expect(review.getByTestId('pack-review-bot')).toHaveCount(3);
		const opsBot = review.getByTestId('pack-review-bot').filter({ hasText: 'Ops Bot' });
		await opsBot.getByTestId('pack-review-bot-toggle').click();
		await expect(opsBot.getByTestId('pack-review-instructions')).toContainText('stay quiet');
		await expect(opsBot.getByTestId('pack-review-routines').locator('li')).toHaveCount(3);
		await expect(opsBot.getByTestId('pack-review-routines')).toContainText('Off');
		await review.getByTestId('pack-review-connections-toggle').click();
		await expect(review.getByTestId('pack-review-connections').locator('li').first()).toHaveAttribute('data-connected', 'false');
		await expect(folderButton(page, 'Ops')).toHaveCount(0);

		// add: success lists the bots made, routines stay off
		await page.getByRole('button', { name: 'Add pack' }).click();
		const ok = page.getByTestId('pack-success');
		await expect(ok).toBeVisible();
		await expect(ok).toHaveAttribute('data-state', 'done');
		await expect(ok.getByTestId('pack-success-bots').locator('li')).toHaveCount(3);
		await expect(ok.getByTestId('pack-success-routines-off')).toContainText('Nothing runs until you turn a routine on');
		await expect(ok.getByTestId('pack-success-missing').locator('li')).not.toHaveCount(0);
		await page.getByRole('button', { name: 'Done' }).click();
		await expect(ok).toHaveCount(0);
		await expect(section.getByTestId('pack-card').filter({ hasText: 'Ops bot' }).getByTestId('pack-added')).toBeVisible();

		await expect(folderButton(page, 'Ops')).toBeVisible();
		for (const name of ['Ops Bot', 'Release Watcher', 'Docs Auditor']) await expect(page.getByRole('link', { name: new RegExp(`^${name}`) }).first()).toBeVisible();
		await ctx.close();
	});

	test('a failed install says which bots were created and which were not', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'pack-partial@example.com');
		await page.goto('/templates');
		await mock(page, (m) => m.templates.failPackAfter(1));
		await page.getByTestId('pack-card').filter({ hasText: 'Founder ops' }).getByTestId('pack-open').click();
		await page.getByRole('button', { name: 'Add pack' }).click();
		const ok = page.getByTestId('pack-success');
		await expect(ok).toHaveAttribute('data-state', 'partial');
		await expect(ok.getByTestId('pack-partial')).toContainText('were not created');
		await expect(ok.getByTestId('pack-success-bots').locator('li')).toHaveCount(1);
		await ctx.close();
	});

	test('a pack file imports through the same review, and a bad file is refused in plain words', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'pack-file@example.com');
		await page.goto('/templates');
		const pack = {
			format: 'synus.pack/v1',
			name: 'My small pack',
			description: 'Two helpers.',
			folders: [{ name: 'Helpers' }],
			bots: [
				{ folder: 'Helpers', bot: { format: 'synus.bot/v1', name: 'Note Taker', instructions: 'Keep notes short.', routines: [{ name: 'Tidy', prompt: 'Tidy notes.', cron: '0 18 * * 5', when: 'Fridays at 18:00' }] } },
				{ folder: 'Helpers', template: 'daily-brief' }
			]
		};
		await page.getByTestId('template-import-input').setInputFiles({ name: 'my.pack.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(pack)) });
		const review = page.getByTestId('pack-review');
		await expect(review.getByTestId('pack-review-name')).toHaveText('My small pack');
		await expect(review.getByTestId('pack-review-bot')).toHaveCount(2);
		await page.getByRole('button', { name: 'Cancel' }).click();
		await expect(review).toHaveCount(0);

		await page.getByTestId('template-import-input').setInputFiles({ name: 'bad.json', mimeType: 'application/json', buffer: Buffer.from('{"format":"nope"}') });
		await expect(page.getByText('not a Synus bot template or setup pack')).toBeVisible();
		await ctx.close();
	});

	test('onboarding offers the packs next to the starter bots', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'pack-onboarding@example.com', { onboard: false });
		await page.goto('/onboarding');
		const packs = page.getByTestId('starter-packs');
		await expect(packs.getByTestId('pack-card')).toHaveCount(2);
		await packs.getByTestId('pack-open').first().click();
		await expect(page.getByTestId('pack-review')).toBeVisible();
		await page.getByRole('button', { name: 'Add pack' }).click();
		await expect(page.getByTestId('pack-success')).toHaveAttribute('data-state', 'done');
		await ctx.close();
	});
});
