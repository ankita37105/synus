import { test, expect, type BrowserContext, type Page } from '@playwright/test';

// Phase 3 bot-to-bot messages (docs/specs/PHASE3-BOT-MESSAGING.md section 2) against the mock:
// "ask @eng …" in an ordinary chat makes the default bot message Engineer: the chat shows
// messaged / message_from / exchange system lines, and the exchange expands into the messages.
// "ping-pong with @eng" bounces until the pair-rate guard stops it (a guard line).

type Hooks = { fastOnboard(): Promise<void> };
const mock = <T,>(page: Page, fn: (m: Hooks) => T | Promise<T>) =>
	page.evaluate(`(${fn.toString()})(window.__synusMock)`) as Promise<T>;

test.describe.configure({ mode: 'serial' });
let ctx: BrowserContext;
let page: Page;

test.beforeAll(async ({ browser }) => {
	ctx = await browser.newContext({ storageState: { cookies: [], origins: [] }, viewport: { width: 1280, height: 900 } });
	page = await ctx.newPage();
	await page.goto('/signup');
	await page.getByLabel('Name').fill('Hana');
	await page.getByLabel('Email').fill('handoffs@example.com');
	await page.getByLabel('Password').fill('hana-pass-12345');
	await page.getByRole('button', { name: 'Sign up' }).click();
	await expect(page).toHaveURL(/\/chat$/);
	await page.waitForFunction(() => !!(window as unknown as { __synusMock?: unknown }).__synusMock);
	await mock(page, (m) => m.fastOnboard());
});
test.afterAll(async () => {
	await ctx.close();
});

async function newChat(text: string) {
	await page.goto('/chat/new');
	await page.getByLabel('Message').fill(text);
	await page.getByRole('button', { name: 'Send' }).click();
	await expect(page).toHaveURL(/\/b\/[^/]+(\/t\/[^/]+)?$/);
}

test('a handoff shows messaged, message from and an exchange that expands', async () => {
	await newChat('Please ask @eng whether the build is green');
	const line = (l: string) => page.locator(`[data-testid="timeline-system-line"][data-line="${l}"]`);
	await expect(line('messaged')).toBeVisible({ timeout: 20_000 });
	await expect(line('messaged')).toContainText('Messaged');
	await expect(line('messaged')).toContainText('Engineer');
	await expect(line('message_from')).toContainText('Message from');
	await expect(line('message_from')).toContainText('Engineer');
	await expect(line('exchange')).toContainText('2 messages with');
	await expect(page.getByTestId('assistant-reply').last()).toContainText('I asked @eng', { timeout: 20_000 });

	// the exchange expands into who said what
	const toggle = line('exchange').getByTestId('system-line-toggle');
	await expect(toggle).toHaveAttribute('aria-expanded', 'false');
	await toggle.click();
	await expect(toggle).toHaveAttribute('aria-expanded', 'true');
	const items = line('exchange').getByTestId('exchange-item');
	await expect(items).toHaveCount(2);
	await expect(items.nth(0)).toHaveAttribute('data-kind', 'message');
	await expect(items.nth(0)).toContainText('whether the build is green');
	await expect(items.nth(1)).toHaveAttribute('data-kind', 'reply');
	await expect(items.nth(1)).toContainText('the build passes');

	// a messaged line opens the same exchange
	await line('messaged').getByTestId('system-line-toggle').click();
	await expect(line('messaged').getByTestId('exchange-item')).toHaveCount(2);

	// it survives a reload (lines come back from the hub with their meta)
	await page.reload();
	await expect(line('exchange')).toContainText('2 messages with');
});

test('a ping-pong between two bots is stopped by the guard', async () => {
	await newChat('Play ping-pong with @eng');
	const guard = page.locator('[data-testid="timeline-system-line"][data-line="guard"]');
	await expect(guard).toBeVisible({ timeout: 20_000 });
	await expect(guard).toHaveAttribute('data-code', 'pair_rate');
	await expect(guard.getByTestId('system-line')).toHaveAttribute('data-kind', 'guard');
	await expect(guard).toContainText('Stopped: these bots messaged each other 6 times in 10 minutes');
	await expect(guard.getByTestId('system-line-toggle')).toHaveCount(0);

	// the exchange before it lists every message, the refused one marked stopped
	const ex = page.locator('[data-testid="timeline-system-line"][data-line="exchange"]');
	await expect(ex).toContainText('6 messages with');
	await ex.getByTestId('system-line-toggle').click();
	await expect(ex.getByTestId('exchange-item')).toHaveCount(7);
	await expect(ex.locator('[data-testid="exchange-item"][data-status="blocked"]')).toContainText('stopped');
	await expect(page.getByTestId('assistant-reply').last()).toContainText('Synus paused us', { timeout: 20_000 });
});
