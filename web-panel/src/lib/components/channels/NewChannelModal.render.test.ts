// NewChannelModal: "To:" chips in pick order, first pick is the Lead, cap of 6, create payload, errors.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import NewChannelModal from './NewChannelModal.svelte';
import { channelsApi, CHANNEL_CAP } from '$lib/api/channels';
import { botDirectory } from '$lib/state/channels.svelte';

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

function seed(n = 8) {
	botDirectory.list = Array.from({ length: n }, (_, i) => ({
		id: `b${i + 1}`,
		handle: `bot${i + 1}`,
		name: `Bot ${i + 1}`,
		look: { shape: 'orb', color: (i % 10) + 1 },
		status: 'idle'
	})) as any;
	botDirectory.everyone = botDirectory.list;
	botDirectory.loaded = true;
}
function show(extra: Record<string, unknown> = {}) {
	const onclose = vi.fn();
	const oncreated = vi.fn();
	render(NewChannelModal, { open: true, onclose, oncreated, ...extra } as any);
	return { onclose, oncreated };
}
const row = (id: string) => document.querySelector<HTMLElement>(`[data-testid="new-channel-bot"][data-bot-id="${id}"]`)!;
const box = (id: string) => row(id).querySelector<HTMLInputElement>('input[type="checkbox"]')!;
const pick = (id: string) => fireEvent.click(box(id));
const to = () => screen.getByTestId('new-channel-to');
const create = () => screen.getByRole('button', { name: 'Create channel' }) as HTMLButtonElement;

describe('NewChannelModal', () => {
	it('starts empty: "To:" legend, placeholder, 0/6 and Create disabled', () => {
		seed();
		show();
		expect(screen.getByText('To:')).toBeTruthy();
		expect(to().textContent).toContain('Pick bots below');
		expect(screen.getByTestId('new-channel-cap').textContent).toContain(`0/${CHANNEL_CAP}`);
		expect(create().disabled).toBe(true);
		expect(screen.getAllByTestId('new-channel-bot')).toHaveLength(8);
	});

	it('picking adds chips in order and only the first carries the Lead marker', async () => {
		seed();
		show();
		await pick('b3');
		await pick('b1');
		const chips = to().querySelectorAll('span.inline-flex');
		expect(chips).toHaveLength(2);
		expect(chips[0]!.textContent).toContain('Bot 3');
		expect(chips[0]!.textContent).toContain('Lead');
		expect(chips[1]!.textContent).toContain('Bot 1');
		expect(chips[1]!.textContent).not.toContain('Lead');
		// the same marker shows on the list row of the first pick only
		expect(row('b3').textContent).toContain('Lead');
		expect(row('b1').textContent).not.toContain('Lead');
		expect(create().disabled).toBe(false);
	});

	it('removing the lead chip promotes the next pick', async () => {
		seed();
		show();
		await pick('b1');
		await pick('b2');
		await fireEvent.click(screen.getByRole('button', { name: 'Remove Bot 1' }));
		const chips = to().querySelectorAll('span.inline-flex');
		expect(chips).toHaveLength(1);
		expect(chips[0]!.textContent).toContain('Bot 2');
		expect(chips[0]!.textContent).toContain('Lead');
		expect(box('b1').checked).toBe(false);
	});

	it('caps at 6: the rest are disabled and the note says so', async () => {
		seed();
		show();
		for (const id of ['b1', 'b2', 'b3', 'b4', 'b5']) await pick(id);
		expect(screen.getByTestId('new-channel-cap').textContent).toContain('Pick up to 6');
		expect(box('b7').disabled).toBe(false);
		await pick('b6');
		expect(screen.getByTestId('new-channel-cap').textContent).toContain("That's the most a channel can hold (6)");
		expect(screen.getByTestId('new-channel-cap').textContent).toContain('6/6');
		expect(box('b7').disabled).toBe(true);
		expect(box('b8').disabled).toBe(true);
		// picked ones stay enabled so they can be unticked
		expect(box('b6').disabled).toBe(false);
		expect(to().querySelectorAll('span.inline-flex')).toHaveLength(6);
		await pick('b6');
		expect(box('b7').disabled).toBe(false);
	});

	it('Create sends the trimmed name, the picks in order and the first as lead', async () => {
		seed();
		const made = { id: 'c1', name: 'Launch', bot_ids: ['b2', 'b1'] } as any;
		const spy = vi.spyOn(channelsApi, 'create').mockResolvedValue(made);
		const { oncreated } = show();
		await fireEvent.input(screen.getByLabelText('Name'), { target: { value: '  Launch  ' } });
		await pick('b2');
		await pick('b1');
		await fireEvent.click(create());
		await waitFor(() => expect(oncreated).toHaveBeenCalledWith(made));
		expect(spy).toHaveBeenCalledWith({ name: 'Launch', bot_ids: ['b2', 'b1'], lead_bot_id: 'b2' });
	});

	it('shows the error and stays open when creating fails', async () => {
		seed();
		vi.spyOn(channelsApi, 'create').mockRejectedValue(new Error('hub said no'));
		const { oncreated } = show();
		await pick('b1');
		await fireEvent.click(create());
		await waitFor(() => expect(screen.getByTestId('new-channel-error').textContent).toContain('hub said no'));
		expect(screen.getByTestId('new-channel-error').getAttribute('role')).toBe('alert');
		expect(oncreated).not.toHaveBeenCalled();
	});

	it('Cancel calls onclose', async () => {
		seed();
		const { onclose } = show();
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('says the bots are loading while the directory is empty', () => {
		botDirectory.list = [];
		botDirectory.everyone = [];
		botDirectory.loaded = true;
		show();
		expect(screen.getByText('Loading your bots…')).toBeTruthy();
	});
});
