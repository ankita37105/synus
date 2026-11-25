import { test, expect, type Browser, type Page } from '@playwright/test';

// Phase 4 in the panel, against the mock hub (src/lib/api/mock/botControls.ts and memory.ts):
// a bot's rules + reviewer, per-bot connector access, the Reviewed list, the memory owner filter and
// the mic -> transcribe -> editable text flow. The bot settings tab and the voice composer are shown
// on /dev/kit (section 13) until the shell mounts them.

type Hooks = {
	fastOnboard(): Promise<void>;
	seedBots(list: { id: string; name: string }[]): Promise<void>;
	setTranscribeFail(m: string | null): void;
	setTranscribeMissing(on: boolean): void;
	setBotConnectorFail(on: boolean): void;
	lastAudio(): { size: number; type: string } | null;
};
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

async function setup(browser: Browser, email: string) {
	const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	const page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Rules');
	await page.getByLabel('Email').fill(email);
	await page.getByLabel('Password').fill('rules-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
	return { ctx, page };
}

async function openKit(page: Page) {
	await page.goto('/dev/kit');
	await expect(page.getByTestId('kit-p4-panel').getByTestId('bot-settings')).toBeVisible();
}

test.describe('bot rules, connectors, reviewed', () => {
	test('save rules + reviewer, toggle a connector, see what was reviewed', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'rules-panel@example.com');
		await openKit(page);
		const panel = page.getByTestId('kit-p4-panel');

		// reviewer starts Off; write rules, an allow entry and Strict, then Save
		const reviewer = panel.getByTestId('bot-reviewer');
		await expect(reviewer.getByRole('button', { name: 'Off' })).toHaveAttribute('aria-pressed', 'true');
		await panel.getByTestId('bot-rules').locator('textarea').fill('Never email anyone outside example.com.');
		await panel.getByTestId('bot-allow').getByTestId('chip-input').fill('github.com');
		await panel.getByTestId('bot-allow').getByTestId('chip-input').press('Enter');
		await reviewer.getByRole('button', { name: 'Strict' }).click();
		await panel.getByTestId('bot-save-bar').getByRole('button', { name: 'Save' }).click();
		await expect(panel.getByTestId('bot-settings')).toHaveAttribute('data-dirty', 'false');

		// still there after a reload (the hub stored it)
		await openKit(page);
		await expect(panel.getByTestId('bot-rules').locator('textarea')).toHaveValue('Never email anyone outside example.com.');
		await expect(panel.getByTestId('bot-allow').getByTestId('chip')).toHaveText(/github\.com/);
		await expect(panel.getByTestId('bot-reviewer').getByRole('button', { name: 'Strict' })).toHaveAttribute('aria-pressed', 'true');

		// connectors: Gmail starts on Read; set Write, which sticks across a reload
		const gmail = panel.getByTestId('bot-connector-row').filter({ hasText: 'Gmail' });
		await expect(gmail).toHaveAttribute('data-access', 'read');
		await gmail.getByTestId('bot-connector-write').click();
		await expect(gmail).toHaveAttribute('data-access', 'write');
		await openKit(page);
		await expect(panel.getByTestId('bot-connector-row').filter({ hasText: 'Gmail' })).toHaveAttribute('data-access', 'write');

		// a refused change goes back and says why
		await mock(page, (m) => m.setBotConnectorFail(true));
		const github = panel.getByTestId('bot-connector-row').filter({ hasText: 'GitHub' });
		await expect(github).toHaveAttribute('data-access', 'off');
		await github.getByTestId('bot-connector-read').click();
		await expect(page.getByRole('alert').filter({ hasText: 'Could not save the connector access' })).toBeVisible();
		await expect(github).toHaveAttribute('data-access', 'off');
		await mock(page, (m) => m.setBotConnectorFail(false));

		// Reviewed: newest first, the Bypass block is marked, the reviewer's escalate says who decided, paging works
		const reviewed = panel.getByTestId('bot-reviewed');
		const rows = reviewed.getByTestId('bot-review-row');
		await expect(rows).toHaveCount(20);
		const bypass = rows.filter({ has: page.getByTestId('bot-review-bypass') });
		await expect(bypass).toHaveCount(1);
		await expect(bypass.getByTestId('bot-review-verdict')).toHaveText('Blocked');
		await expect(bypass).toContainText('Decided by your block list');
		await expect(bypass).toContainText('Bypass does not lift this');
		const asked = rows.filter({ hasText: 'partner@other.org' });
		await expect(asked.getByTestId('bot-review-verdict')).toHaveText('Asked you');
		await expect(asked).toContainText('Decided by the reviewer');
		await reviewed.getByRole('button', { name: 'Load more' }).click();
		await expect(rows).toHaveCount(30);
		await expect(reviewed.getByRole('button', { name: 'Load more' })).toHaveCount(0);
		await ctx.close();
	});

	test('a rule the hub refuses shows its message and keeps the form', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'rules-refused@example.com');
		await openKit(page);
		const panel = page.getByTestId('kit-p4-panel');
		await panel.getByTestId('bot-rules').locator('textarea').fill('x'.repeat(4001));
		await panel.getByTestId('bot-save-bar').getByRole('button', { name: 'Save' }).click();
		await expect(panel.getByTestId('bot-error').first()).toContainText('4,000');
		await expect(panel.getByTestId('bot-settings')).toHaveAttribute('data-dirty', 'true');
		await ctx.close();
	});
});

test.describe('memory by bot', () => {
	test('filter by All, Shared and one bot; each row shows its scope', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'memory-bots@example.com');
		// the memory mock's bot-private rows belong to these two bots
		await mock(page, (m) => m.seedBots([{ id: 'bot-ana', name: 'Analytics Agent' }, { id: 'bot-ron', name: 'Rankem Engineer' }]));
		await page.goto('/memory');
		const rows = page.getByTestId('memory-list').last().getByTestId('memory-row');
		await expect(rows).toHaveCount(50);
		await expect(page.getByTestId('memory-owner-all')).toHaveAttribute('aria-pressed', 'true');
		// both kinds are on the page
		await expect(rows.getByTestId('memory-scope').first()).toBeVisible();

		await page.getByTestId('memory-owner').getByRole('button', { name: 'Analytics Agent' }).click();
		await expect(page.getByTestId('memory-owner-bot-bot-ana')).toHaveAttribute('aria-pressed', 'true');
		await expect.poll(async () => rows.count()).toBeLessThan(50);
		const n = await rows.count();
		expect(n).toBeGreaterThan(0);
		for (const t of await rows.getByTestId('memory-scope').allTextContents()) expect(t).toContain('Only Analytics Agent');
		expect(await rows.getByTestId('memory-scope').count()).toBe(n);

		await page.getByTestId('memory-owner-shared').click();
		await expect(page.getByTestId('memory-owner-shared')).toHaveAttribute('aria-pressed', 'true');
		await expect(rows).toHaveCount(40); // 60 seeded, 20 of them belong to one bot
		for (const t of await rows.getByTestId('memory-scope').allTextContents()) expect(t.trim()).toBe('Shared');

		await page.getByTestId('memory-owner-all').click();
		await expect(rows.getByTestId('memory-scope').filter({ hasText: 'Only Rankem Engineer' }).first()).toBeVisible();
		await ctx.close();
	});
});

test.describe('voice to text', () => {
	test('mic records, transcribes, and the text is editable and not sent', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'mic-text@example.com');
		await openKit(page);
		const comp = page.getByTestId('kit-p4-composer');
		const input = comp.getByTestId('composer-v2-input');

		await comp.getByTestId('mic-button').click();
		await expect(comp.getByTestId('mic')).toHaveAttribute('data-state', 'recording');
		await comp.getByTestId('mic-button').click();
		await expect(input).toHaveValue('Please summarise this week pull requests.');
		expect(await mock(page, (m) => m.lastAudio())).toMatchObject({ type: 'audio/webm' });
		await expect(page.getByTestId('kit-p4-sent')).toHaveText('Nothing sent yet.');
		await expect(comp.getByTestId('composer-v2-files')).toHaveCount(0);

		// editable, then sent only when the person says so
		await input.fill('Please summarise last week pull requests.');
		await comp.getByTestId('composer-v2-send').click();
		await expect(page.getByTestId('kit-p4-sent')).toContainText('last week');

		// no key on the hub: the hub's own sentence is shown, the field is untouched
		const msg = 'Add an OpenAI or Groq key in Settings → Models to transcribe audio';
		await mock(page, (m) => m.setTranscribeFail('Add an OpenAI or Groq key in Settings → Models to transcribe audio'));
		await expect(input).toHaveValue('');
		await comp.getByTestId('mic-button').click();
		await comp.getByTestId('mic-button').click();
		await expect(comp.getByTestId('composer-v2-note')).toContainText(msg);
		await expect(page.getByRole('alert').filter({ hasText: 'Add an OpenAI or Groq key' })).toBeVisible();
		await expect(input).toHaveValue('');
		await ctx.close();
	});

	// the real chat composer (ChatView): same flow, with a stand-in microphone
	test('the chat composer mic gives editable text, and falls back to a file on a hub without transcribe', async ({ browser }) => {
		const { ctx, page } = await setup(browser, 'mic-chat@example.com');
		await page.addInitScript(() => {
			class FakeMR {
				state = 'inactive';
				mimeType = 'audio/webm';
				ondataavailable: ((e: { data: Blob }) => void) | null = null;
				onstop: (() => void) | null = null;
				static isTypeSupported() {
					return true;
				}
				start() {
					this.state = 'recording';
				}
				stop() {
					this.state = 'inactive';
					this.ondataavailable?.({ data: new Blob([new Uint8Array(4096)], { type: 'audio/webm' }) });
					this.onstop?.();
				}
			}
			(globalThis as unknown as { MediaRecorder: unknown }).MediaRecorder = FakeMR;
			Object.defineProperty(navigator, 'mediaDevices', {
				configurable: true,
				value: { getUserMedia: async () => ({ getTracks: () => [] }) }
			});
		});
		await page.goto('/chat');
		await expect(page).toHaveURL(/\/b\/[^/]+$/);
		const comp = page.getByTestId('composer');
		const input = comp.getByRole('textbox', { name: 'Message' });

		await comp.getByTestId('mic-button').click();
		await expect(comp.getByTestId('mic')).toHaveAttribute('data-state', 'recording');
		await comp.getByTestId('mic-button').click();
		await expect(input).toHaveValue('Please summarise this week pull requests.');
		// editable, and not sent by itself
		await expect(page.getByTestId('message-user')).toHaveCount(0);
		await input.fill('');

		// older hub: the recording is attached as an audio file instead
		await mock(page, (m) => m.setTranscribeMissing(true));
		await comp.getByTestId('mic-button').click();
		await comp.getByTestId('mic-button').click();
		await expect(comp.getByText(/\.webm/)).toBeVisible();
		await expect(input).toHaveValue('');
		await ctx.close();
	});
});
