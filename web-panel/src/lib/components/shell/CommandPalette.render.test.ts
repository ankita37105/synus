// CommandPalette rendered: Ctrl+K opens, typing filters, arrows + Enter navigate, Escape and the
// backdrop close, empty state. Assertions use roles and names, not classes.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';

const goto = vi.hoisted(() => vi.fn(async () => {}));
vi.mock('$app/navigation', () => ({ goto }));

import CommandPalette from './CommandPalette.svelte';
import { api } from '$lib/api';
import { bots } from '$lib/state/bots.svelte';
import { app } from '$lib/state/app.svelte';
import { channels } from '$lib/state/channels.svelte';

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
	goto.mockClear();
	vi.spyOn(api, 'searchMessages').mockResolvedValue([]);
	const mk = (id: string, name: string, label: string, sort: number) =>
		({
			id, handle: id, name, label, instructions: '', avatar: { shape: 'orb', color: 3 }, folder_id: null,
			pinned: false, hidden: false, sort, model: '', node_id: '', notify: true, is_default: sort === 0,
			dm_thread_id: null, memory_policy: 'shared+private', created_at: sort, updated_at: sort, archived_at: null
		}) as any;
	bots.list = [mk('b1', 'Nova', 'Research', 0), mk('b2', 'Engineer', 'Coding', 1)];
	bots.currentId = 'b1';
	channels.list = [{ id: 'c1', name: 'Launch week', last_preview: 'ready?' } as any];
	app.threads = [
		{ id: 't1', bot_id: 'b2', title: 'Fix the flaky build', kind: 'chat', updated_at: 1_700_000_000, last_preview: '' } as any
	];
});
afterEach(() => {
	cleanup();
	document.body.innerHTML = '';
	bots.list = [];
	bots.currentId = null;
	channels.list = [];
	app.threads = [];
});

const openPalette = async () => {
	await fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
	return screen.findByRole('combobox');
};
const options = () => screen.queryAllByRole('option');
const optionNames = () => options().map((o) => o.textContent!.trim());

describe('CommandPalette', () => {
	it('is closed until Ctrl+K, then opens a labelled dialog with the input focused', async () => {
		render(CommandPalette);
		expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull();
		const input = await openPalette();
		const dialog = screen.getByRole('dialog', { name: 'Command palette' });
		expect(dialog.getAttribute('aria-modal')).toBe('true');
		await waitFor(() => expect(document.activeElement).toBe(input));
		expect(screen.getByRole('listbox', { name: 'Results' })).toBeTruthy();
	});

	it('Cmd+K opens too, and Ctrl+K again toggles it closed', async () => {
		render(CommandPalette);
		await fireEvent.keyDown(window, { key: 'k', metaKey: true });
		await screen.findByRole('dialog', { name: 'Command palette' });
		await fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
	});

	it('lists bots, channels, chats and actions grouped, with the first option selected', async () => {
		render(CommandPalette);
		await openPalette();
		const names = optionNames().join('|');
		for (const n of ['Nova', 'Engineer', 'Launch week', 'Fix the flaky build', 'New bot', 'Settings']) expect(names).toContain(n);
		expect(options()[0]!.getAttribute('aria-selected')).toBe('true');
		expect(screen.getAllByRole('group').map((g) => g.getAttribute('aria-label'))).toEqual(['Actions', 'Bots', 'Channels', 'Chats']);
	});

	it('typing filters the results and keeps the combobox pointing at the active option', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'flaky' } });
		await waitFor(() => expect(optionNames()).toHaveLength(1));
		expect(optionNames()[0]).toContain('Fix the flaky build');
		expect(input.getAttribute('aria-activedescendant')).toBe(options()[0]!.id);
	});

	it('shows an empty message when nothing matches', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'qqqzzzxx' } });
		await waitFor(() => expect(screen.getByText(/Nothing matches/)).toBeTruthy());
		expect(options()).toHaveLength(0);
	});

	it('Enter on the top match navigates to it and closes the palette', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'Engineer' } });
		await waitFor(() => expect(optionNames()[0]).toContain('Engineer'));
		await fireEvent.keyDown(input, { key: 'Enter' });
		expect(goto).toHaveBeenCalledWith('/b/b2');
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
	});

	it('ArrowDown moves the selection and Enter opens that one (a channel)', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'launch' } });
		await waitFor(() => expect(optionNames().some((n) => n.includes('Launch week'))).toBe(true));
		const idx = optionNames().findIndex((n) => n.includes('Launch week'));
		for (let i = 0; i < idx; i++) await fireEvent.keyDown(input, { key: 'ArrowDown' });
		expect(options()[idx]!.getAttribute('aria-selected')).toBe('true');
		await fireEvent.keyDown(input, { key: 'Enter' });
		expect(goto).toHaveBeenCalledWith('/chat/channel/c1');
	});

	it('ArrowUp from the first option wraps to the last', async () => {
		render(CommandPalette);
		const input = await openPalette();
		const n = options().length;
		await fireEvent.keyDown(input, { key: 'ArrowUp' });
		expect(options()[n - 1]!.getAttribute('aria-selected')).toBe('true');
	});

	it('clicking an option runs it', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'flaky' } });
		await waitFor(() => expect(options()).toHaveLength(1));
		await fireEvent.click(options()[0]!);
		expect(goto).toHaveBeenCalledWith('/b/b2/t/t1');
	});

	it('Escape closes it without navigating', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.keyDown(input, { key: 'Escape' });
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
		expect(goto).not.toHaveBeenCalled();
	});

	it('clicking the backdrop closes it', async () => {
		render(CommandPalette);
		await openPalette();
		await fireEvent.click(screen.getByRole('button', { name: 'Close command palette' }));
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
	});

	it('announces the result count in a polite status', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'flaky' } });
		await waitFor(() => {
			const s = screen.getAllByRole('status').find((e) => /result/.test(e.textContent ?? ''));
			expect(s?.textContent).toBe('1 result');
		});
	});

	it('reopening starts with an empty query', async () => {
		render(CommandPalette);
		const input = await openPalette();
		await fireEvent.input(input, { target: { value: 'flaky' } });
		await fireEvent.keyDown(input, { key: 'Escape' });
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
		const again = await openPalette();
		expect((again as HTMLInputElement).value).toBe('');
	});

	describe('shortcuts', () => {
		const typing = () => {
			const ta = document.createElement('textarea');
			document.body.appendChild(ta);
			ta.focus();
			return ta;
		};

		it('Ctrl+N and Alt+N start a new chat while the composer is focused', async () => {
			render(CommandPalette);
			const ta = typing();
			await fireEvent.keyDown(ta, { key: 'n', ctrlKey: true });
			await waitFor(() => expect(goto).toHaveBeenCalledWith('/b/b1/new'));
			goto.mockClear();
			await fireEvent.keyDown(ta, { key: 'n', code: 'KeyN', altKey: true });
			await waitFor(() => expect(goto).toHaveBeenCalledWith('/b/b1/new'));
		});

		it('Alt+2 and Ctrl+2 jump to the second bot while typing', async () => {
			render(CommandPalette);
			const ta = typing();
			await fireEvent.keyDown(ta, { key: '2', code: 'Digit2', altKey: true });
			expect(goto).toHaveBeenCalledWith('/b/b2');
			goto.mockClear();
			await fireEvent.keyDown(ta, { key: '2', ctrlKey: true });
			expect(goto).toHaveBeenCalledWith('/b/b2');
		});

		it('AltGr (Ctrl+Alt) combos do nothing', async () => {
			render(CommandPalette);
			const ta = typing();
			await fireEvent.keyDown(ta, { key: '2', code: 'Digit2', altKey: true, ctrlKey: true });
			await fireEvent.keyDown(ta, { key: 'n', code: 'KeyN', altKey: true, ctrlKey: true });
			expect(goto).not.toHaveBeenCalled();
		});

		it('a bare ? is ignored while typing but opens the sheet otherwise', async () => {
			render(CommandPalette);
			const ta = typing();
			await fireEvent.keyDown(ta, { key: '?', shiftKey: true });
			expect(screen.queryByRole('dialog', { name: 'Keyboard shortcuts' })).toBeNull();
			ta.blur();
			await fireEvent.keyDown(window, { key: '?', shiftKey: true });
			await screen.findByRole('dialog', { name: 'Keyboard shortcuts' });
		});

		it('other shortcuts stay quiet while another dialog is open, but Ctrl+K still opens the palette on top', async () => {
			render(CommandPalette);
			const other = document.createElement('div');
			other.setAttribute('role', 'dialog');
			other.setAttribute('aria-modal', 'true');
			document.body.appendChild(other);
			await fireEvent.keyDown(window, { key: '2', ctrlKey: true });
			expect(goto).not.toHaveBeenCalled();
			await fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
			await screen.findByRole('dialog', { name: 'Command palette' });
		});

		it('the sheet lists the Alt variants', async () => {
			render(CommandPalette);
			await fireEvent.keyDown(window, { key: '?', shiftKey: true });
			const dlg = await screen.findByRole('dialog', { name: 'Keyboard shortcuts' });
			expect(dlg.textContent).toContain('Alt');
			expect(dlg.textContent).toContain('1 to 9');
		});
	});

	describe('message search', () => {
		it('hides hits of the old query as soon as the query changes, so Enter cannot open them', async () => {
			const hit = {
				message_id: 'm9', thread_id: 't1', thread_title: 'Old thread', bot_id: 'b2', role: 'assistant',
				snippet: 'zebra stripes', matches: [[0, 5]], created_at: 1
			} as any;
			const spy = vi.spyOn(api, 'searchMessages').mockResolvedValue([hit]);
			render(CommandPalette);
			const input = await openPalette();
			await fireEvent.input(input, { target: { value: 'zebra' } });
			await waitFor(() => expect(options().some((o) => o.textContent!.includes('zebra stripes'))).toBe(true));
			// the next query is still in flight: the old hit must be gone and Enter must not open it
			spy.mockImplementation(() => new Promise(() => {}));
			await fireEvent.input(input, { target: { value: 'zebrax' } });
			await waitFor(() => expect(options().some((o) => o.textContent!.includes('zebra stripes'))).toBe(false));
			await fireEvent.keyDown(input, { key: 'Enter' });
			expect(goto).not.toHaveBeenCalledWith(expect.stringContaining('#m-m9'));
		});

		it('opening a hit asks the bubble to highlight, again for the same hit', async () => {
			const { deepLink } = await import('$lib/state/deeplink.svelte');
			const hit = {
				message_id: 'm9', thread_id: 't1', thread_title: 'Old thread', bot_id: 'b2', role: 'assistant',
				snippet: 'zebra stripes', matches: [[0, 5]], created_at: 1
			} as any;
			vi.spyOn(api, 'searchMessages').mockResolvedValue([hit]);
			render(CommandPalette);
			const n0 = deepLink.nonce;
			for (let k = 1; k <= 2; k++) {
				const input = await openPalette();
				await fireEvent.input(input, { target: { value: 'zebra' } });
				await waitFor(() => expect(options().some((o) => o.textContent!.includes('zebra stripes'))).toBe(true));
				await fireEvent.click(options().find((o) => o.textContent!.includes('zebra stripes'))!);
				await waitFor(() => expect(deepLink.nonce).toBe(n0 + k));
				expect(deepLink.id).toBe('m-m9');
				await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
			}
		});
	});
});

