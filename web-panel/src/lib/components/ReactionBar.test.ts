// ReactionBar: chips toggle, the picker adds one of six emojis, Escape closes it, failures roll back.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { Message, Reaction } from '$lib/api/types';

const setReaction = vi.fn<(id: string, emoji: string, on: boolean) => Promise<Reaction[]>>();
// a failing call is a plain function: vitest's spy would leave its own copy of the rejection unhandled
let failNext = false;
vi.mock('$lib/api', () => ({
	api: { setReaction: (...a: [string, string, boolean]) => (failNext ? (async () => { throw new Error('nope'); })() : setReaction(...a)) }
}));

import ReactionBar from './ReactionBar.svelte';
import { live } from '$lib/state/live.svelte';
import { withReaction, QUICK_REACTIONS } from '$lib/util/reactions';

const msg = (reactions?: Reaction[]): Message => ({
	id: 'm1', thread_id: 't1', role: 'assistant', content: 'hi', created_at: 1, reactions
});

let comps: ReturnType<typeof mount>[] = [];
function show(m: Message, props: Record<string, unknown> = {}) {
	live.messages['t1'] = [m];
	const c = mount(ReactionBar, { target: document.body, props: { get message() { return live.messages['t1'][0]; }, ...props } });
	comps.push(c);
	flushSync();
}
const tick = () => new Promise((r) => setTimeout(r, 0));
const q = (s: string) => document.querySelector<HTMLElement>(s);
const qa = (s: string) => [...document.querySelectorAll<HTMLElement>(s)];

beforeEach(() => {
	setReaction.mockReset();
	failNext = false;
});
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
	live.messages = {};
});

describe('withReaction', () => {
	it('adds, counts and removes', () => {
		let l = withReaction(undefined, '👍', true);
		expect(l).toEqual([{ emoji: '👍', count: 1, mine: true }]);
		expect(withReaction(l, '👍', true)).toBe(l);
		l = withReaction([{ emoji: '👍', count: 2, mine: false }], '👍', true);
		expect(l[0]).toMatchObject({ count: 3, mine: true });
		expect(withReaction(l, '👍', false)[0]).toMatchObject({ count: 2, mine: false });
		expect(withReaction([{ emoji: '👍', count: 1, mine: true }], '👍', false)).toEqual([]);
	});
});

describe('ReactionBar', () => {
	it('shows chips with counts and marks mine', () => {
		show(msg([{ emoji: '👍', count: 2, mine: true }, { emoji: '🎉', count: 1, mine: false }]), { showAdd: false });
		const chips = qa('[data-testid="reaction-chip"]');
		expect(chips).toHaveLength(2);
		expect(chips[0].getAttribute('aria-pressed')).toBe('true');
		expect(chips[0].textContent).toContain('2');
		expect(chips[1].getAttribute('aria-pressed')).toBe('false');
		expect(q('[data-testid="reaction-add"]')).toBeNull();
	});

	it('renders nothing for chips when there are none', () => {
		show(msg(), { showAdd: false });
		expect(q('[data-testid="reaction-chips"]')).toBeNull();
	});

	it('clicking my chip removes it (optimistic, then the hub list)', async () => {
		setReaction.mockResolvedValue([]);
		show(msg([{ emoji: '👍', count: 1, mine: true }]), { showAdd: false });
		q('[data-testid="reaction-chip"]')!.click();
		flushSync();
		expect(live.messages['t1'][0].reactions).toEqual([]);
		expect(setReaction).toHaveBeenCalledWith('m1', '👍', false);
		await tick();
		expect(live.messages['t1'][0].reactions).toEqual([]);
	});

	it('the add button opens a six-emoji picker; picking adds and closes it', async () => {
		setReaction.mockResolvedValue([{ emoji: '🎉', count: 1, mine: true }]);
		show(msg(), { showChips: false });
		const add = q('[data-testid="reaction-add"]')!;
		expect(add.getAttribute('aria-expanded')).toBe('false');
		add.click();
		flushSync();
		expect(add.getAttribute('aria-expanded')).toBe('true');
		const picks = qa('[data-testid="reaction-pick"]');
		expect(picks.map((p) => p.dataset.emoji)).toEqual([...QUICK_REACTIONS]);
		picks.find((p) => p.dataset.emoji === '🎉')!.click();
		flushSync();
		expect(setReaction).toHaveBeenCalledWith('m1', '🎉', true);
		expect(q('[data-testid="reaction-picker"]')).toBeNull();
		await tick();
		expect(live.messages['t1'][0].reactions).toEqual([{ emoji: '🎉', count: 1, mine: true }]);
	});

	it('Escape closes the picker and returns focus to the button', () => {
		show(msg(), { showChips: false });
		const add = q('[data-testid="reaction-add"]')!;
		add.click();
		flushSync();
		q('[data-testid="reaction-pick"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		flushSync();
		expect(q('[data-testid="reaction-picker"]')).toBeNull();
		expect(document.activeElement).toBe(add);
	});

	it('rolls back when the hub refuses', async () => {
		failNext = true;
		show(msg([{ emoji: '👍', count: 1, mine: true }]), { showAdd: false });
		q('[data-testid="reaction-chip"]')!.click();
		await tick();
		expect(live.messages['t1'][0].reactions).toEqual([{ emoji: '👍', count: 1, mine: true }]);
	});
});
