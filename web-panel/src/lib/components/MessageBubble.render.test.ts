// MessageBubble rendered: user pill, bot bubbles split, Reply only with onreply, the "More actions" menu
// (items depend on callbacks), the quote callback, voice memo rendering, reaction chips.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import MessageBubble from './MessageBubble.svelte';
import { botDirectory } from '$lib/state/channels.svelte';
import type { Message } from '$lib/api/types';

vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/'), params: {}, route: { id: null }, status: 200, error: null, data: {}, state: {}, form: null },
	navigating: { to: null },
	updated: { current: false, check: async () => false }
}));

// jsdom has no Web Animations; svelte transitions call element.animate
beforeEach(() => {
	if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = function () {};
	if (!Element.prototype.animate)
		Element.prototype.animate = function () {
			const a = { cancel() {}, finish() {}, onfinish: null as null | (() => void), play() {}, pause() {}, currentTime: 0 };
			setTimeout(() => a.onfinish?.(), 0);
			return a as unknown as Animation;
		};
});

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

const msg = (over: Partial<Message> = {}): Message => ({
	id: 'm1',
	thread_id: 't1',
	role: 'assistant',
	content: 'Hello there.',
	created_at: 1_700_000_000,
	...over
});
const show = (message: Message, props: Record<string, unknown> = {}) => render(MessageBubble, { message, ...props } as any);

async function openMore() {
	await fireEvent.click(screen.getByTestId('message-more'));
	return screen.findAllByRole('menuitem');
}

describe('MessageBubble: user', () => {
	it('renders a right-aligned pill with the text and no reply or action row', () => {
		show(msg({ role: 'user', content: 'Ship it' }), { onreply: vi.fn() });
		const pill = screen.getByTestId('user-bubble');
		expect(pill.textContent).toContain('Ship it');
		expect(screen.queryByTestId('reply-to-bot')).toBeNull();
		expect(screen.queryByTestId('reply-actions')).toBeNull();
		expect(screen.queryByTestId('assistant-reply')).toBeNull();
	});

	it('shows attached files as chips and strips the marker lines from the text', () => {
		show(msg({ role: 'user', content: 'See this\n[Attached file: notes.pdf (file_id: f1)]' }));
		const pill = screen.getByTestId('user-bubble');
		expect(pill.textContent).toContain('See this');
		expect(pill.textContent).not.toContain('file_id');
		const chip = screen.getByTestId('message-attachment');
		expect(chip.textContent).toContain('notes.pdf');
	});

	it('renders a voice memo with its transcript instead of plain text', () => {
		show(
			msg({
				role: 'user',
				content: '[Voice memo transcript]\nremind me at noon\n\n[Attached file: voice-2026-12-01-1412.webm (file_id: a1)]'
			})
		);
		expect(screen.getByTestId('voice-memo')).toBeTruthy();
		expect(screen.getByTestId('voice-memo-play')).toBeTruthy();
		expect(screen.queryByText('[Voice memo transcript]')).toBeNull();
	});

	it('shows reaction chips under the pill', () => {
		show(msg({ role: 'user', content: 'hi', reactions: [{ emoji: '👍', count: 2, mine: true }] }));
		const chip = screen.getByTestId('reaction-chip');
		expect(chip.dataset.emoji).toBe('👍');
		expect(chip.getAttribute('aria-pressed')).toBe('true');
	});

	it('a bot-to-bot message is a "From <bot>" bubble, not a user pill', () => {
		botDirectory.loaded = true;
		botDirectory.everyone = [{ id: 'b2', handle: 'eng', name: 'Engineer', look: { shape: 'square', color: 2 }, status: 'idle' } as any];
		show(msg({ role: 'user', content: 'Is CI green?', author_kind: 'bot', author_bot_id: 'b2' }));
		const el = screen.getByTestId('bot-message-in');
		expect(el.textContent).toContain('From Engineer');
		expect(el.textContent).toContain('Is CI green?');
		expect(screen.queryByTestId('user-bubble')).toBeNull();
		botDirectory.everyone = [];
	});

	it('falls back to "another bot" for an unknown author', () => {
		botDirectory.loaded = true;
		botDirectory.everyone = [];
		show(msg({ role: 'user', content: 'psst', author_kind: 'bot', author_bot_id: 'zz' }));
		expect(screen.getByTestId('bot-message-in').textContent).toContain('From another bot');
	});
});

describe('MessageBubble: bot reply', () => {
	it('splits a few short plain paragraphs into separate bubbles', () => {
		show(msg({ content: 'First thought.\n\nSecond thought.\n\nThird.' }));
		expect(screen.getAllByTestId('reply-bubble')).toHaveLength(3);
	});

	it('keeps structured markdown as one bubble', () => {
		show(msg({ content: 'Steps:\n\n- one\n- two\n\nDone.' }));
		expect(screen.getAllByTestId('reply-bubble')).toHaveLength(1);
	});

	it('has Copy but no Reply button without onreply', () => {
		show(msg());
		expect(screen.getByRole('button', { name: 'Copy reply' })).toBeTruthy();
		expect(screen.queryByTestId('reply-to-bot')).toBeNull();
	});

	it('shows Reply (named) only with onreply and calls it', async () => {
		const onreply = vi.fn();
		show(msg(), { onreply, replyName: 'Nova' });
		const btn = screen.getByTestId('reply-to-bot');
		expect(btn.getAttribute('aria-label')).toBe('Reply to Nova');
		await fireEvent.click(btn);
		expect(onreply).toHaveBeenCalledOnce();
	});

	it('Reply falls back to a plain label without replyName', () => {
		show(msg(), { onreply: vi.fn() });
		expect(screen.getByTestId('reply-to-bot').getAttribute('aria-label')).toBe('Reply');
	});

	it('Retry needs both canRetry and onretry', async () => {
		const onretry = vi.fn();
		show(msg(), { onretry });
		expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
		cleanup();
		show(msg(), { onretry, canRetry: true });
		await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
		expect(onretry).toHaveBeenCalledOnce();
	});

	it('shows reaction chips for a reply and marks mine as pressed', () => {
		show(
			msg({
				reactions: [
					{ emoji: '🎉', count: 3, mine: false },
					{ emoji: '❤️', count: 1, mine: true }
				]
			})
		);
		const chips = screen.getAllByTestId('reaction-chip');
		expect(chips.map((c) => c.dataset.emoji)).toEqual(['🎉', '❤️']);
		expect(chips.map((c) => c.getAttribute('aria-pressed'))).toEqual(['false', 'true']);
		expect(chips[0]!.getAttribute('aria-label')).toMatch(/3 reactions/);
	});

	it('an empty finished reply says "No response" and offers Reply and Retry', () => {
		show(msg({ content: '' }), { onreply: vi.fn(), onretry: vi.fn(), canRetry: true });
		expect(screen.getByTestId('no-response')).toBeTruthy();
		expect(screen.getByTestId('reply-to-bot')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
		expect(screen.queryByTestId('reply-actions')).toBeNull();
	});

	it('a streaming reply has no action row yet', () => {
		show(msg({ content: 'partial', streaming: true }));
		expect(screen.queryByTestId('reply-actions')).toBeNull();
	});
});

describe('MessageBubble: more menu', () => {
	it('lists Copy text and Copy link to message by default, and no Quote or Retry', async () => {
		show(msg());
		const trigger = screen.getByTestId('message-more');
		expect(trigger.getAttribute('aria-haspopup')).toBe('menu');
		expect(trigger.getAttribute('aria-expanded')).toBe('false');
		const items = await openMore();
		expect(trigger.getAttribute('aria-expanded')).toBe('true');
		expect(items.map((i) => i.textContent!.trim())).toEqual(['Copy text', 'Copy link to message']);
	});

	it('adds Quote in reply with onquote and Retry with canRetry + onretry', async () => {
		show(msg(), { onquote: vi.fn(), onretry: vi.fn(), canRetry: true });
		const items = await openMore();
		expect(items.map((i) => i.textContent!.trim())).toEqual(['Copy text', 'Quote in reply', 'Copy link to message', 'Retry']);
	});

	it('Quote in reply hands the first three lines as a block quote and closes the menu', async () => {
		const onquote = vi.fn();
		show(msg({ content: 'line one\n\nline two\nline three\nline four' }), { onquote });
		await openMore();
		await fireEvent.click(screen.getByRole('menuitem', { name: /Quote in reply/ }));
		expect(onquote).toHaveBeenCalledOnce();
		expect(onquote).toHaveBeenCalledWith('> line one\n> line two\n> line three\n');
		await waitFor(() => expect(screen.queryAllByRole('menuitem')).toHaveLength(0));
	});

	it('truncates a very long quoted line to 200 characters plus an ellipsis', async () => {
		const onquote = vi.fn();
		show(msg({ content: 'x'.repeat(300) }), { onquote });
		await openMore();
		await fireEvent.click(screen.getByRole('menuitem', { name: /Quote in reply/ }));
		expect(onquote).toHaveBeenCalledWith(`> ${'x'.repeat(200)}…\n`);
	});

	it('Copy text writes the message to the clipboard and Copy link writes a #m-<id> URL', async () => {
		const writeText = vi.fn(async (_text: string) => {});
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		show(msg({ id: 'abc', content: 'copy me' }));
		await openMore();
		await fireEvent.click(screen.getByRole('menuitem', { name: /Copy text/ }));
		await waitFor(() => expect(writeText).toHaveBeenCalledWith('copy me'));
		await openMore();
		await fireEvent.click(screen.getByRole('menuitem', { name: /Copy link to message/ }));
		await waitFor(() => expect(writeText).toHaveBeenCalledTimes(2));
		expect(String(writeText.mock.calls[1]![0])).toMatch(/#m-abc$/);
	});

	it('Retry from the menu calls onretry', async () => {
		const onretry = vi.fn();
		show(msg(), { onretry, canRetry: true });
		await openMore();
		const menu = screen.getAllByRole('menuitem');
		await fireEvent.click(within(menu[0]!.parentElement!).getByRole('menuitem', { name: /Retry/ }));
		expect(onretry).toHaveBeenCalledOnce();
	});
});

describe('MessageBubble: system', () => {
	it('renders a plain system line as centred text', () => {
		show(msg({ role: 'system', content: 'Nova joined' }));
		expect(screen.getByText('Nova joined')).toBeTruthy();
		expect(screen.queryByTestId('assistant-reply')).toBeNull();
		expect(screen.queryByTestId('user-bubble')).toBeNull();
	});
});

describe('deep link highlight', () => {
	const msg = { id: 'mx1', role: 'assistant', content: 'hello there', thread_id: 't', created_at: 1 } as unknown as Message;
	it('highlights again each time the same message is requested, and scrolls to it', async () => {
		const { deepLink } = await import('$lib/state/deeplink.svelte');
		const scroll = vi.fn();
		Element.prototype.scrollIntoView = scroll;
		render(MessageBubble, { message: msg });
		const el = () => document.getElementById('m-mx1')!;
		expect(el().className).not.toContain('ring-2');
		deepLink.jump('m-mx1');
		await waitFor(() => expect(el().className).toContain('ring-2'));
		await waitFor(() => expect(scroll).toHaveBeenCalledTimes(1));
		await waitFor(() => expect(el().className).not.toContain('ring-2'), { timeout: 4000 });
		deepLink.jump('m-mx1');
		await waitFor(() => expect(el().className).toContain('ring-2'));
		await waitFor(() => expect(scroll).toHaveBeenCalledTimes(2));
	});
	it('ignores a request for another message', async () => {
		const { deepLink } = await import('$lib/state/deeplink.svelte');
		render(MessageBubble, { message: msg });
		deepLink.jump('m-other');
		await new Promise((r) => setTimeout(r, 20));
		expect(document.getElementById('m-mx1')!.className).not.toContain('ring-2');
	});
});

describe('MessageBubble: reasoning of a task reply', () => {
	it('leaves the "Thinking…" row to the task block when the reply belongs to a task', async () => {
		const { live } = await import('$lib/state/live.svelte');
		live.tasks = { tk1: { id: 'tk1', thread_id: 't1', status: 'running', started_at: 1_700_000_000 } as any };
		live.thinking = { m1: 'considering options' };
		show(msg({ content: '', streaming: true, task_id: 'tk1' }));
		expect(screen.queryByTestId('thinking')).toBeNull();
		live.tasks = {};
		live.thinking = {};
	});

	it('still shows its own reasoning toggle for a reply without a task', async () => {
		const { live } = await import('$lib/state/live.svelte');
		live.thinking = { m1: 'considering options' };
		show(msg({ content: '', streaming: true }));
		expect(screen.getByTestId('thinking')).toBeTruthy();
		live.thinking = {};
	});
});
