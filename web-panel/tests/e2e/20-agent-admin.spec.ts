import { test, expect, type Page } from '@playwright/test';

// U18: managing the agent on a server (mock hub). Uses the onboarded user's pinned, online node.

type Hooks = {
	__synusMock: { nodes(): { id: string; status: string }[]; setNodeStatus(id: string, s: string): void };
	__synusAgentMock: {
		failNext(pattern: string, status: number, code: string, message: string): void;
		lastTokenPush(): unknown;
		state(id: string): unknown;
	};
};

async function nodeId(page: Page): Promise<string> {
	await page.goto('/chat/new');
	await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
	const id = await page.evaluate(() => (window as unknown as Hooks).__synusMock.nodes().find((n) => n.status === 'online')?.id);
	expect(id).toBeTruthy();
	return id!;
}
async function open(page: Page, tab: string) {
	const id = await nodeId(page);
	await page.goto(`/servers/${id}/agent/${tab}`);
	await expect(page.getByRole('heading', { level: 1 })).toContainText('Agent on');
	return id;
}

test('agent page: /agent redirects to skills and every tab is reachable', async ({ page }) => {
	const id = await nodeId(page);
	await page.goto(`/servers/${id}/agent`);
	await expect(page).toHaveURL(new RegExp(`/servers/${id}/agent/skills$`));
	const nav = page.getByRole('navigation', { name: 'Agent' });
	for (const [label, h] of [
		['Model & approvals', 'Model'],
		['Tools', 'Tools'],
		['Chat apps', 'Chat apps'],
		['Memory', 'Memory'],
		['Sessions', 'Sessions'],
		['Skills', 'Skills']
	]) {
		await nav.getByRole('link', { name: label }).click();
		await expect(nav.getByRole('link', { name: label })).toHaveAttribute('aria-current', 'page');
		await expect(page.getByRole('heading', { level: 2, name: h, exact: true })).toBeVisible();
	}
});

test('skills: list, filter, install from the hub, remove', async ({ page }) => {
	await open(page, 'skills');
	const rows = page.getByTestId('skill-row');
	await expect(rows).toHaveCount(3);
	await page.getByLabel('Filter skills').fill('travel');
	await expect(rows).toHaveCount(1);
	await expect(rows.first()).toHaveAttribute('data-name', 'itinerary-builder');
	await page.getByLabel('Filter skills').fill('');

	// unknown name: the hub's error is shown on the field
	await page.getByRole('textbox', { name: 'Install a skill' }).fill('no-such-skill');
	await page.getByRole('button', { name: 'Install', exact: true }).click();
	await expect(page.getByText('No skill called “no-such-skill”')).toBeVisible();

	await page.getByRole('textbox', { name: 'Install a skill' }).fill('cold-email-sequence');
	await page.getByRole('button', { name: 'Install', exact: true }).click();
	await expect(page.getByText('Installed cold-email-sequence.')).toBeVisible();
	await expect(rows).toHaveCount(4);
	await expect(page.getByRole('textbox', { name: 'Install a skill' })).toHaveValue('');

	await page.getByRole('button', { name: 'Remove cold-email-sequence' }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
	await expect(page.getByText('Removed cold-email-sequence.')).toBeVisible();
	await expect(rows).toHaveCount(3);
});

test('model & approvals: current model, approval mode, timeout validation, health check', async ({ page }) => {
	const id = await open(page, 'model');
	await expect(page.getByTestId('model-current')).toContainText('gpt-4.1');

	await page.getByRole('button', { name: 'Ask every time' }).click();
	await expect(page.getByTestId('mode-help')).toContainText('before every command');
	await page.getByRole('button', { name: 'Off', exact: true }).click();
	await expect(page.getByTestId('mode-help')).toContainText('Never asks');
	await page.getByRole('button', { name: 'Ask every time' }).click();

	await page.getByLabel('Wait for an answer (seconds)').fill('5');
	await page.getByRole('button', { name: 'Save approvals' }).click();
	await expect(page.getByText('Use a whole number of seconds from 30 to 3600.')).toBeVisible();
	await page.getByLabel('Wait for an answer (seconds)').fill('600');
	await page.getByLabel('Risky steps in scheduled jobs').selectOption('deny');
	await page.getByLabel(/Offer “Always allow”/).uncheck();
	await page.getByRole('button', { name: 'Save approvals' }).click();
	await expect(page.getByText('Approval settings saved.')).toBeVisible();

	const cfg = (await page.evaluate((nid) => (window as unknown as Hooks).__synusAgentMock.state(nid), id)) as {
		config: { approvals: Record<string, unknown> };
	};
	expect(cfg.config.approvals).toEqual({ mode: 'manual', timeout: 600, allow_always: false, cron: 'deny' });

	// survives a reload
	await page.reload();
	await expect(page.getByRole('button', { name: 'Ask every time' })).toHaveAttribute('aria-pressed', 'true');
	await expect(page.getByLabel('Wait for an answer (seconds)')).toHaveValue('600');

	await page.getByRole('button', { name: 'Run check' }).click();
	await expect(page.getByTestId('doctor-check')).toHaveCount(4);
	await expect(page.getByTestId('doctor-check').filter({ hasText: 'Browser libraries' })).toHaveAttribute('data-status', 'warn');
});

test('tools: toggling a toolset updates disabled_toolsets', async ({ page }) => {
	const id = await open(page, 'tools');
	const web = page.getByTestId('toolset-row').filter({ hasText: 'Web search' });
	await expect(page.getByTestId('toolset-row').filter({ hasText: 'Browser' })).toContainText('Needs setup');
	await web.getByRole('button', { name: '2 tools' }).click();
	await expect(web).toContainText('web_search, web_extract');
	await web.getByRole('switch', { name: 'Turn off Web search' }).click();
	await expect(page.getByText('Web search turned off.')).toBeVisible();
	await expect(web.getByRole('switch')).toHaveAttribute('aria-checked', 'false');
	const st = (await page.evaluate((nid) => (window as unknown as Hooks).__synusAgentMock.state(nid), id)) as {
		config: { disabled_toolsets: string[] };
	};
	expect(st.config.disabled_toolsets.sort()).toEqual(['browser', 'image_gen', 'web']);
});

test('chat apps: Telegram token is sealed, enable shows connected, replace token', async ({ page }) => {
	const TOKEN = '123456789:AAE2E-telegram-token-0123456789abcdef';
	await open(page, 'chat-apps');
	const tg = page.getByTestId('platform-telegram');
	await expect(tg.getByTestId('platform-state')).toHaveText('Not set up');
	await expect(page.getByTestId('platform-discord').getByTestId('platform-state')).toHaveText('Not set up');

	await tg.getByLabel('Telegram bot token').fill('not a token');
	await tg.getByRole('button', { name: 'Save token' }).click();
	await expect(tg.getByText('That does not look like a Telegram bot token.')).toBeVisible();

	await tg.getByLabel('Telegram bot token').fill(TOKEN);
	await tg.getByRole('button', { name: 'Save token' }).click();
	await expect(page.getByText('Telegram token saved on your server.')).toBeVisible();
	await expect(tg.getByTestId('platform-state')).toHaveText('Off');

	// only ciphertext reached the hub
	const pushed = JSON.stringify(await page.evaluate(() => (window as unknown as Hooks).__synusAgentMock.lastTokenPush()));
	expect(pushed).toContain('"platform":"telegram"');
	expect(pushed).not.toContain(TOKEN);
	expect(pushed).not.toContain('AAE2E');

	await tg.getByRole('switch', { name: 'Turn on Telegram' }).click();
	await expect(tg.getByTestId('platform-state')).toHaveText('Connected');
	await expect(tg.getByTestId('pairing-help')).toContainText('pairing code');

	await tg.getByRole('button', { name: 'Replace token' }).click();
	await expect(tg.getByLabel('Telegram bot token')).toBeVisible();
	await tg.getByRole('button', { name: 'Cancel' }).click();
	await expect(tg.getByLabel('Telegram bot token')).toHaveCount(0);

	// turning it off keeps the token
	await tg.getByRole('switch', { name: 'Turn off Telegram' }).click();
	await expect(tg.getByTestId('platform-state')).toHaveText('Off');
});

test('memory: edit and save MEMORY.md, the limit is enforced', async ({ page }) => {
	await open(page, 'memory');
	const mem = page.getByTestId('memory-MEMORY.md');
	const box = mem.getByLabel('MEMORY.md contents');
	await expect(box).toHaveValue(/blog lives in/);
	await expect(mem.getByRole('button', { name: 'Save MEMORY.md' })).toBeDisabled();
	await box.fill('- Blog moved to ~/sites/blog');
	await mem.getByRole('button', { name: 'Save MEMORY.md' }).click();
	await expect(page.getByText('MEMORY.md saved.')).toBeVisible();
	await page.reload();
	await expect(page.getByTestId('memory-MEMORY.md').getByLabel('MEMORY.md contents')).toHaveValue('- Blog moved to ~/sites/blog');

	const user = page.getByTestId('memory-USER.md');
	await user.getByLabel('USER.md contents').fill('x'.repeat(1400));
	await expect(user).toContainText('1400 / 1375 characters');
	await user.getByRole('button', { name: 'Save USER.md' }).click();
	await expect(page.getByText('USER.md can hold at most 1375 characters.')).toBeVisible();
});

test('sessions: list, open messages, delete', async ({ page }) => {
	await open(page, 'sessions');
	const rows = page.getByTestId('session-row');
	await expect(rows).toHaveCount(2);
	await expect(rows.first()).toContainText('Synus chat');
	await rows.first().getByRole('button', { name: /^Set up nginx/ }).click();
	await expect(rows.first().getByTestId('session-messages')).toContainText('nginx now serves');
	await page.getByRole('button', { name: /Delete session Set up nginx/ }).click();
	await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
	await expect(page.getByText('Session deleted from the server.')).toBeVisible();
	await expect(rows).toHaveCount(1);
});

test('offline server and unsupported calls show a clear notice', async ({ page }) => {
	const id = await open(page, 'skills');
	await expect(page.getByTestId('skill-row').first()).toBeVisible();
	// an older link that does not know the call
	await page.evaluate(() =>
		(window as unknown as Hooks).__synusAgentMock.failNext('/agent/v1/toolsets$', 501, 'not_implemented', 'not implemented')
	);
	await page.getByRole('navigation', { name: 'Agent' }).getByRole('link', { name: 'Tools' }).click();
	await expect(page.getByTestId('agent-notice')).toHaveAttribute('data-kind', 'unsupported');
	await page.getByRole('button', { name: 'Try again' }).click();
	await expect(page.getByTestId('toolset-row').first()).toBeVisible();

	await page.evaluate((nid) => (window as unknown as Hooks).__synusMock.setNodeStatus(nid, 'offline'), id);
	await page.getByRole('navigation', { name: 'Agent' }).getByRole('link', { name: 'Memory' }).click();
	await expect(page.getByTestId('agent-notice')).toHaveAttribute('data-kind', 'offline');
	await expect(page.getByText('Your server is offline')).toBeVisible();
	await expect(page.getByTestId('agent-node-status')).toHaveText('Offline');
});
