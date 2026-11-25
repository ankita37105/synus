import { test, expect, type Browser, type Page } from '@playwright/test';

// Bot templates (synus.bot/v1) against the mock hub (src/lib/api/mock/templates.ts): gallery, review, install,
// share link (public /t/{link}), export refusal, file import, the "New bot" interview and the onboarding starters.
// The gallery is bot-templates/*.json at the repo root (18 files).

type Hooks = { fastOnboard(): Promise<void>; templates: { setAgentInstructions(t: string): void; galleryCount(): number } };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function setup(browser: Browser, email: string, opts: { onboard?: boolean } = {}) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Tpl');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('template-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	if (opts.onboard !== false) await mock(page, (m) => m.fastOnboard());
	return { ctx, page };
}

const cards = (page: Page) => page.getByTestId('template-card');

test.describe('bot templates', () => {
	test('gallery lists 18 templates, filters, reviews and installs one', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-gallery@example.com');
		await page.goto('/templates');
		await expect(page.getByRole('heading', { level: 1, name: 'Templates' })).toBeVisible();
		await expect(cards(page)).toHaveCount(18);

		// category and search filters
		await page.getByTestId('template-gallery').getByRole('button', { name: 'Engineering', exact: true }).click();
		await expect(cards(page)).toHaveCount(3);
		await page.getByTestId('template-gallery').getByRole('button', { name: 'All', exact: true }).click();
		await expect(cards(page)).toHaveCount(18);
		await page.getByTestId('template-search').fill('daily brief');
		await expect(cards(page)).toHaveCount(1);
		await expect(cards(page).first()).toContainText('Daily Brief');
		await page.getByTestId('template-search').fill('zzzz-nothing');
		await expect(page.getByTestId('template-empty')).toBeVisible();
		await page.getByTestId('template-search').fill('');

		// the review: untrusted note, instructions as plain text, routines off, nothing created yet
		await cards(page).filter({ hasText: 'Daily Brief' }).getByTestId('template-open').click();
		const review = page.getByTestId('template-review');
		await expect(review).toBeVisible();
		await expect(review).toHaveAttribute('data-template-id', 'daily-brief');
		await expect(review.getByTestId('template-review-untrusted')).toContainText('Read this before adding');
		await expect(review.getByTestId('template-review-instructions')).not.toBeEmpty();
		await review.locator('[data-section="routines"]').click();
		await expect(review.getByRole('list', { name: 'Routines' })).toContainText('Off');
		await review.locator('[data-section="connections"]').click();
		await expect(review.getByRole('list', { name: 'Connections' }).locator('li').first()).toHaveAttribute('data-connected', 'false');

		// add: success shows the new bot, routines OFF and the connectors still to connect
		await page.getByRole('button', { name: 'Add bot' }).click();
		const ok = page.getByTestId('install-success');
		await expect(ok).toBeVisible();
		await expect(ok.getByTestId('install-bot-name')).toHaveText('Daily Brief');
		await expect(ok.getByTestId('install-routines').locator('li').first()).toContainText('Off');
		await expect(ok.getByTestId('install-routines').locator('li').first()).toHaveAttribute('data-enabled', 'false');
		await expect(ok.getByTestId('install-missing').locator('li')).not.toHaveCount(0);
		await expect(ok.getByTestId('install-connect').getByRole('link', { name: 'Connect' })).toHaveAttribute('href', '/settings/connectors');
		await page.getByRole('button', { name: 'Done' }).click();
		await expect(ok).toHaveCount(0);
		await expect(cards(page).filter({ hasText: 'Daily Brief' }).getByTestId('template-add')).toHaveAttribute('data-state', 'added');

		// the card's quick Add also goes through the review first
		await cards(page).filter({ hasText: 'Lead Finder' }).getByTestId('template-add').click();
		await expect(page.getByTestId('template-review')).toHaveAttribute('data-template-id', 'lead-finder');
		await page.getByRole('button', { name: 'Cancel' }).click();
		await expect(page.getByTestId('template-review')).toHaveCount(0);
		await ctx.close();
	});

	test('share: export, create a link, open it logged out, stop sharing', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-share@example.com');
		await page.goto('/templates');
		await page.getByTestId('templates-share').getByRole('link').click();
		await expect(page).toHaveURL(/\/templates\/share\/agent$/);
		const flow = page.getByTestId('share-flow');
		await expect(flow.getByTestId('share-template')).toBeVisible();
		// the default bot has a memory with an email and a phone number: left out, and listed
		await expect(flow.getByTestId('share-stripped')).toContainText('memories[1]');
		await expect(flow.getByTestId('share-template')).toHaveAttribute('data-status', 'draft');
		await flow.getByRole('button', { name: 'Create link' }).click();
		await expect(flow.getByTestId('share-template')).toHaveAttribute('data-status', 'shared');
		const link = await flow.getByTestId('share-template-link').inputValue();
		expect(link).toMatch(/\/t\/[a-z0-9]+$/);

		// "View details" opens the review of its own manifest
		await flow.getByRole('button', { name: 'View details' }).click();
		await expect(page.getByTestId('template-review')).toBeVisible();
		await expect(page.getByTestId('template-review-instructions')).toContainText('general assistant');
		await page.getByRole('button', { name: 'Cancel' }).click();

		// a logged-out visitor sees the manifest
		const anon = await browser.newContext({ viewport: { width: 1280, height: 900 } });
		// the mock hub lives in the browser: share its state with the visitor through the same origin storage
		const state = await page.evaluate(() => ({ t: localStorage.getItem('synus.mock.templates'), s: localStorage.getItem('synus.mock.state') }));
		await anon.addInitScript((st) => {
			if (localStorage.getItem('synus.mock.seeded')) return; // seed once, later writes from the test stay
			localStorage.setItem('synus.mock.seeded', '1');
			if (st.t) localStorage.setItem('synus.mock.templates', st.t);
			if (st.s) localStorage.setItem('synus.mock.state', st.s);
		}, state);
		const visitor = await anon.newPage();
		await visitor.goto(new URL(link).pathname);
		const pub = visitor.getByTestId('public-template');
		await expect(pub).toBeVisible();
		await expect(visitor).toHaveURL(/\/t\//);
		await expect(pub.getByTestId('public-template-untrusted')).toBeVisible();
		await expect(pub.getByTestId('public-template-instructions').first()).toContainText('general assistant');
		await expect(pub.getByTestId('public-template-memories')).toContainText('Keep answers short');
		await expect(pub.getByTestId('public-template-memories')).not.toContainText('maya@example.com');
		await expect(pub.getByTestId('public-template-download')).toHaveAttribute('href', /\/t\/[a-z0-9]+\?format=json$/);
		const id = new URL(link).pathname.split('/').pop()!;
		await expect(pub.getByTestId('public-template-add').getByRole('link')).toHaveAttribute('href', `/templates?link=${id}`);

		// stop sharing: the old link is gone at once
		await flow.getByRole('button', { name: 'Stop sharing' }).click();
		await expect(flow.getByTestId('share-template')).toHaveAttribute('data-status', 'draft');
		// the visitor's copy of the hub is a snapshot: refresh it from the owner's page, then reload
		const after = await page.evaluate(() => localStorage.getItem('synus.mock.templates'));
		await visitor.evaluate((t) => localStorage.setItem('synus.mock.templates', t ?? ''), after);
		await visitor.reload();
		await expect(visitor.getByTestId('public-template-gone')).toBeVisible();
		await anon.close();
		await ctx.close();
	});

	test('export is refused when the instructions contain a secret', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-secret@example.com');
		await mock(page, (m) => m.templates.setAgentInstructions('Use the key sk-live-ABCDEF1234567890 to call the API.'));
		await page.goto('/templates/share/agent');
		const refused = page.getByTestId('share-refused');
		await expect(refused).toBeVisible();
		await expect(refused).toContainText('Not shared');
		await expect(page.getByTestId('share-findings')).toContainText('instructions');
		await expect(page.getByTestId('share-findings')).toContainText('API key');
		await expect(page.getByTestId('share-template')).toHaveCount(0);
		await ctx.close();
	});

	test('import a file, review it, and add it; bad files and pasted links are handled', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-import@example.com');
		await page.goto('/templates');
		const manifest = {
			format: 'synus.bot/v1',
			name: 'Imported Helper',
			label: 'Helper',
			description: 'Made from a file.',
			category: 'Ops',
			look: { shape: 'hex', color: 4 },
			instructions: 'Help with <b>things</b>. Never act without asking.',
			memories: [
				{ kind: 'fact', text: 'Prefers short answers.' },
				{ kind: 'fact', text: 'Call me on 415 555 0134 any time.' }
			],
			skills: ['unknown-skill-x'],
			connectors: ['slack'],
			routines: [{ name: 'Weekly note', prompt: 'Write a note.', cron: '0 9 * * 1', when: 'Mondays at 9:00', quiet: true }]
		};
		await page.getByTestId('template-import-input').setInputFiles({
			name: 'helper.json',
			mimeType: 'application/json',
			buffer: Buffer.from(JSON.stringify(manifest))
		});
		const review = page.getByTestId('template-review');
		await expect(review).toBeVisible();
		await expect(review.getByTestId('template-review-instructions')).toHaveText('Help with <b>things</b>. Never act without asking.'); // plain text
		await expect(review.getByTestId('template-review-notes')).toContainText('memories[1]'); // phone number removed
		await expect(review.getByTestId('template-review-notes')).toContainText('unknown-skill-x');
		await page.getByRole('button', { name: 'Add bot' }).click();
		const ok = page.getByTestId('install-success');
		await expect(ok.getByTestId('install-bot-name')).toHaveText('Imported Helper');
		await expect(ok).toContainText('1 memory');
		await page.getByRole('button', { name: 'Done' }).click();

		// not a template
		await page.getByTestId('template-import-input').setInputFiles({ name: 'x.json', mimeType: 'application/json', buffer: Buffer.from('{"hello":1}') });
		await expect(page.getByText('This is not a Synus bot template')).toBeVisible();

		// a pasted link that does not exist
		await page.getByTestId('template-link-input').fill('http://localhost/t/doesnotexist1');
		await page.getByTestId('template-link-form').getByRole('button', { name: 'Review' }).click();
		await expect(page.getByText(/no longer available/i)).toBeVisible();
		await page.getByTestId('template-link-input').fill('x');
		await page.getByTestId('template-link-form').getByRole('button', { name: 'Review' }).click();
		await expect(page.getByTestId('template-link-error')).toBeVisible();
		await ctx.close();
	});

	test('New bot interview: answers, proposal, edit, create; and the cancel path', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-interview@example.com');
		await page.goto('/templates');
		await page.getByTestId('templates-new-bot').getByRole('link').click();
		await expect(page).toHaveURL(/\/bots\/new$/);

		const run = page.getByTestId('interview');
		await expect(run.getByTestId('interview-msg').first()).toContainText('What should the new bot do?');
		await run.getByTestId('interview-input').fill('Write my daily brief of calendar and email every morning');
		await run.getByTestId('interview-send').getByRole('button').click();
		// when: ChoiceCard
		const when = run.getByTestId('interview-when');
		await expect(when.getByTestId('choice-option')).toHaveCount(4);
		await when.getByTestId('choice-option').filter({ hasText: 'Every morning' }).click();
		// apps: ChoiceCard with a suggestion, None and a typed answer
		const apps = run.getByTestId('interview-apps');
		await expect(apps.getByTestId('choice-option').filter({ hasText: 'None' })).toBeVisible();
		await apps.getByTestId('choice-text').fill('Slack, Gmail');
		await apps.getByTestId('choice-text-send').click();
		// name: suggested and editable
		const name = run.getByTestId('interview-name');
		await expect(name).not.toHaveValue('');
		await name.fill('Morning Brief Bot');
		await run.getByTestId('interview-name-next').getByRole('button').click();

		// the proposal as a ChoiceCard: routines OFF, connectors listed
		const proposal = run.getByTestId('interview-proposal');
		await expect(proposal).toBeVisible();
		await expect(proposal).toHaveAttribute('data-name', 'Morning Brief Bot');
		await expect(proposal.getByTestId('choice-detail')).toContainText('off until you turn it on');
		await expect(proposal.getByTestId('choice-detail')).toContainText('Slack');
		await expect(proposal.getByTestId('choice-option')).toHaveCount(3);

		// Edit: change the name, back to the proposal
		await proposal.getByTestId('choice-option').filter({ hasText: 'Edit first' }).click();
		const form = run.getByTestId('interview-edit-form');
		await expect(form).toBeVisible();
		await form.getByLabel('Name').fill('Brief Buddy');
		await form.getByLabel('Label').fill('Briefing');
		await run.getByTestId('interview-edit-save').getByRole('button').click();
		const second = run.getByTestId('interview-proposal').last();
		await expect(second).toHaveAttribute('data-name', 'Brief Buddy');

		// Create
		let callback = '';
		await second.getByTestId('choice-option').filter({ hasText: 'Create it' }).click();
		const created = run.getByTestId('interview-created');
		await expect(created).toBeVisible();
		await expect(created.getByTestId('interview-created-line')).toHaveText('Created Brief Buddy');
		await expect(created).toContainText('turned off');
		void callback;

		// start over, then take the Cancel path
		await run.getByTestId('interview-restart').getByRole('button').click();
		await run.getByTestId('interview-input').fill('Track competitor pricing');
		await run.getByTestId('interview-send').getByRole('button').click();
		await run.getByTestId('interview-when').getByTestId('choice-option').filter({ hasText: 'Only when I ask' }).click();
		await run.getByTestId('interview-apps').getByTestId('choice-option').filter({ hasText: 'None' }).click();
		await run.getByTestId('interview-name-next').getByRole('button').click();
		const p2 = run.getByTestId('interview-proposal');
		await expect(p2.getByTestId('choice-detail')).toContainText('none (works when you ask)');
		await p2.getByTestId('choice-option').filter({ hasText: 'Cancel' }).click();
		await expect(run.getByTestId('interview-msg').filter({ hasText: 'Cancelled. Nothing was created.' })).toBeVisible();
		await expect(run.getByTestId('interview-created')).toHaveCount(0);
		await expect(run.getByTestId('interview-restart')).toBeVisible();
		await ctx.close();
	});

	test('onboarding shows the starter bots and adds one through the review', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'tpl-onboarding@example.com', { onboard: false });
		await page.goto('/onboarding');
		const starters = page.getByTestId('starter-bots');
		await expect(starters).toBeVisible();
		await expect(starters.getByRole('heading', { name: 'Start with a bot' })).toBeVisible();
		await expect(starters.getByTestId('template-card')).toHaveCount(6);
		await expect(starters.getByTestId('starter-see-all')).toHaveAttribute('href', '/templates');
		// the guided setup is still there
		await expect(page.getByRole('heading', { name: 'Connect your server' })).toBeVisible();
		await starters.getByTestId('template-add').first().click();
		await expect(page.getByTestId('template-review')).toBeVisible();
		await page.getByRole('button', { name: 'Add bot' }).click();
		await expect(page.getByTestId('install-success')).toBeVisible();
		await ctx.close();
	});
});
