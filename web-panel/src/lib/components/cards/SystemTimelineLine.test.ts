// SystemTimelineLine: meta.line -> SystemLine, bot names from the directory, exchange expands.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import SystemTimelineLine from './SystemTimelineLine.svelte';
import { channelsApi } from '$lib/api/channels';
import { botDirectory } from '$lib/state/channels.svelte';

afterEach(() => cleanup());

function seed() {
	botDirectory.list = [
		{ id: 'b1', handle: 'nova', name: 'Nova', look: { shape: 'orb', color: 6 }, status: 'idle' },
		{ id: 'b2', handle: 'eng', name: 'Engineer', look: { shape: 'square', color: 2 }, status: 'idle' }
	];
	botDirectory.loaded = true;
}
const msg = (meta: unknown, content = 'fallback') => ({ id: 'm1', role: 'system' as const, content, created_at: 1_700_000_000, meta: JSON.stringify(meta) });

describe('SystemTimelineLine', () => {
	it('renders messaged with the bot name and expands into the exchange', async () => {
		seed();
		const ex = vi.spyOn(channelsApi, 'exchange').mockResolvedValue([
			{ id: 'l1', from_bot_id: 'b1', to_bot_id: 'b2', kind: 'message', text: 'Is the build green?', status: 'answered', created_at: 1 },
			{ id: 'l2', from_bot_id: 'b2', to_bot_id: 'b1', kind: 'reply', text: 'Yes, all green.', status: 'delivered', created_at: 2 }
		]);
		render(SystemTimelineLine, { message: msg({ line: 'messaged', bots: ['b2'], link_id: 'l1', text: 'Is the build green?' }) });
		const line = screen.getByTestId('system-line');
		expect(line.dataset.kind).toBe('messaged');
		expect(line.textContent).toContain('Messaged');
		expect(line.textContent).toContain('Engineer');
		await fireEvent.click(screen.getByTestId('system-line-toggle'));
		await waitFor(() => expect(screen.getAllByTestId('exchange-item')).toHaveLength(2));
		expect(ex).toHaveBeenCalledWith('l1');
		expect(screen.getByTestId('exchange-list').textContent).toContain('Yes, all green.');
		expect(screen.getByTestId('open-pair').getAttribute('href')).toBe('/b/b1/with/b2');
	});

	it('renders a guard line with its reason, not expandable', () => {
		seed();
		render(SystemTimelineLine, {
			message: msg({ line: 'guard', bots: ['b1', 'b2'], code: 'pair_rate', text: 'Stopped: these bots messaged each other 6 times in 10 minutes' })
		});
		expect(screen.getByTestId('timeline-system-line').dataset.code).toBe('pair_rate');
		expect(screen.getByTestId('system-line').dataset.kind).toBe('guard');
		expect(screen.getByTestId('system-line').textContent).toContain('6 times in 10 minutes');
		expect(screen.queryByTestId('system-line-toggle')).toBeNull();
	});

	it('joined / left / lead lines name the bot', () => {
		seed();
		render(SystemTimelineLine, { message: msg({ line: 'lead', bots: ['b2'] }) });
		expect(screen.getByTestId('system-line').textContent).toContain('Engineer');
		expect(screen.getByTestId('system-line').textContent).toContain('now leads the channel');
	});

	it('renders nothing without meta', () => {
		render(SystemTimelineLine, { message: { id: 'm', role: 'system', content: 'x', created_at: 1, meta: '' } });
		expect(screen.queryByTestId('system-line')).toBeNull();
	});
});
