// ChannelMembers: "N of cap" count, lead first with a Lead chip, per-member menu (Make lead / Remove),
// the add picker (search, excludes members) and the cap (add disabled, explanation shown).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import ChannelMembers from './ChannelMembers.svelte';
import type { BotSummary } from '$lib/bots/types';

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
});

const bot = (id: string, name: string, label?: string): BotSummary => ({
	id,
	name,
	label,
	look: { shape: 'orb', color: 3 },
	status: 'idle'
});
const A = bot('a', 'Atlas', 'Research');
const B = bot('b', 'Birch');
const C = bot('c', 'Cedar', 'Writing');
const D = bot('d', 'Dune');

function show(props: Record<string, unknown>) {
	return render(ChannelMembers, { members: [A, B], bench: [A, B, C, D], ...props } as any);
}
const rowNames = () => screen.getAllByTestId('channel-member').map((r) => r.dataset.botId);

describe('ChannelMembers', () => {
	it('shows the count and one row per member', () => {
		show({});
		expect(screen.getByTestId('channel-members-count').textContent).toBe('2 of 6');
		expect(rowNames()).toEqual(['a', 'b']);
	});

	it('puts the lead first and marks it', () => {
		show({ leadId: 'b' });
		expect(rowNames()).toEqual(['b', 'a']);
		const rows = screen.getAllByTestId('channel-member');
		expect(rows[0]!.dataset.lead).toBe('true');
		expect(rows[0]!.textContent).toContain('Lead');
		expect(rows[1]!.dataset.lead).toBeUndefined();
		expect(rows[1]!.textContent).not.toContain('Lead');
	});

	it('shows an empty message with no members', () => {
		show({ members: [] });
		expect(screen.getByText(/No bots yet/)).toBeTruthy();
		expect(screen.queryAllByTestId('channel-member')).toHaveLength(0);
	});

	it('a non-lead member menu offers Make lead and Remove, and fires the callbacks', async () => {
		const onsetlead = vi.fn();
		const onremove = vi.fn();
		show({ leadId: 'a', onsetlead, onremove });
		const more = screen.getByRole('button', { name: 'Options for Birch' });
		await fireEvent.click(more);
		await fireEvent.click(await screen.findByRole('menuitem', { name: /Make lead/ }));
		expect(onsetlead).toHaveBeenCalledWith(B);
		await fireEvent.click(screen.getByRole('button', { name: 'Options for Birch' }));
		await fireEvent.click(await screen.findByRole('menuitem', { name: /Remove from channel/ }));
		expect(onremove).toHaveBeenCalledWith(B);
	});

	it('the lead menu has Remove but no Make lead', async () => {
		show({ leadId: 'a' });
		await fireEvent.click(screen.getByRole('button', { name: 'Options for Atlas' }));
		const items = await screen.findAllByRole('menuitem');
		expect(items.map((i) => i.dataset.action)).toEqual(['remove']);
	});

	it('the add picker lists only bots that are not members and adds the one clicked', async () => {
		const onadd = vi.fn();
		show({ onadd });
		const add = screen.getByTestId('channel-add-member');
		expect((add as HTMLButtonElement).disabled).toBe(false);
		await fireEvent.click(add);
		const opts = await screen.findAllByTestId('channel-add-option');
		expect(opts.map((o) => o.dataset.botId)).toEqual(['c', 'd']);
		await fireEvent.click(opts[0]!);
		expect(onadd).toHaveBeenCalledWith(C);
	});

	it('typing in the picker filters by name or label and says when nothing matches', async () => {
		show({});
		await fireEvent.click(screen.getByTestId('channel-add-member'));
		const search = await screen.findByTestId('channel-add-search');
		await fireEvent.input(search, { target: { value: 'writ' } });
		await waitFor(() => expect(screen.getAllByTestId('channel-add-option').map((o) => o.dataset.botId)).toEqual(['c']));
		await fireEvent.input(search, { target: { value: 'zzz' } });
		await waitFor(() => expect(screen.getByRole('status').textContent).toContain('No bots match'));
	});

	it('says everything is already here when the bench has no one else', async () => {
		show({ bench: [A, B] });
		await fireEvent.click(screen.getByTestId('channel-add-member'));
		await waitFor(() => expect(screen.getByRole('status').textContent).toContain('already here'));
	});

	it('at the cap the add button is disabled and the note explains why', () => {
		const six = ['1', '2', '3', '4', '5', '6'].map((n) => bot(n, `Bot ${n}`));
		show({ members: six, bench: [...six, D] });
		expect(screen.getByTestId('channel-members-count').textContent).toBe('6 of 6');
		const add = screen.getByTestId('channel-add-member') as HTMLButtonElement;
		expect(add.disabled).toBe(true);
		expect(add.getAttribute('aria-describedby')).toBe(screen.getByTestId('channel-cap-note').id);
		expect(screen.getByTestId('channel-cap-note').textContent).toContain('full: up to 6 bots');
	});

	it('honours a custom cap', () => {
		show({ cap: 2 });
		expect(screen.getByTestId('channel-members-count').textContent).toBe('2 of 2');
		expect((screen.getByTestId('channel-add-member') as HTMLButtonElement).disabled).toBe(true);
	});
});
