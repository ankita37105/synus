// BotPairView: both directions in order, a coloured name label per run, Close pill, empty and error states.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import BotPairView from './BotPairView.svelte';
import { channelsApi } from '$lib/api/channels';
import { botDirectory } from '$lib/state/channels.svelte';

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

function seed() {
	botDirectory.list = [
		{ id: 'b1', handle: 'nova', name: 'Nova', look: { shape: 'orb', color: 6 }, status: 'idle' },
		{ id: 'b2', handle: 'eng', name: 'Engineer', look: { shape: 'square', color: 2 }, status: 'idle' }
	];
	botDirectory.loaded = true;
}
const link = (id: string, from: string, to: string, text: string, at: number, status = 'answered') => ({
	id, from_bot_id: from, to_bot_id: to, kind: from === 'b1' ? 'message' : 'reply', text, status, created_at: at
});

describe('BotPairView', () => {
	it('shows every message in order with name labels, once per run, and closes', async () => {
		seed();
		const pair = vi.spyOn(channelsApi, 'pair').mockResolvedValue([
			link('l1', 'b1', 'b2', 'Is the build green?', 1_700_000_000),
			link('l2', 'b1', 'b2', 'Also the lint?', 1_700_000_005),
			link('l3', 'b2', 'b1', 'Yes, all green.', 1_700_000_010)
		]);
		const onclose = vi.fn();
		render(BotPairView, { botId: 'b1', otherId: 'b2', onclose });
		await waitFor(() => expect(screen.getAllByTestId('pair-message')).toHaveLength(3));
		expect(pair).toHaveBeenCalledWith('b1', 'b2');
		expect(screen.getByTestId('pair-title').textContent).toContain('Nova');
		expect(screen.getByTestId('pair-title').textContent).toContain('Engineer');
		const msgs = screen.getAllByTestId('pair-message');
		expect(msgs.map((m) => m.dataset.side)).toEqual(['a', 'a', 'b']);
		expect(msgs[2]!.textContent).toContain('Yes, all green.');
		// first of a run carries the name label: Nova once, Engineer once
		expect(screen.getAllByTestId('pair-name').map((n) => n.textContent)).toEqual(['Nova', 'Engineer']);
		expect(screen.getAllByTestId('pair-stamp')).toHaveLength(1);
		await fireEvent.click(screen.getByTestId('pair-close'));
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('says so when the bots have not talked, and shows a load error', async () => {
		seed();
		vi.spyOn(channelsApi, 'pair').mockResolvedValueOnce([]);
		render(BotPairView, { botId: 'b1', otherId: 'b2' });
		await waitFor(() => expect(screen.getByTestId('pair-empty')).toBeTruthy());
		expect(screen.queryByTestId('pair-close')).toBeNull();
		cleanup();
		vi.spyOn(channelsApi, 'pair').mockRejectedValueOnce(new Error('boom'));
		render(BotPairView, { botId: 'b1', otherId: 'b2' });
		await waitFor(() => expect(screen.getByTestId('pair-error')).toBeTruthy());
	});
});
