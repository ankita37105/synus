// WorkCard: the pill says the state in words, actions call back with their value, long detail
// gets a "More" toggle, and a running card's elapsed time ticks from one shared clock.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import type { WorkItem, WorkState } from '$lib/bots/types';

// the avatar is another builder's component: keep this test about the card
vi.mock('$lib/components/bots/BotAvatar.svelte', () => ({ default: function BotAvatarStub() {} }));

import WorkCard, { WORK_LABEL, elapsedText } from './WorkCard.svelte';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
	vi.useRealTimers();
});

function show(props: Record<string, unknown>) {
	const c = mount(WorkCard, { target: document.body, props: props as any });
	comps.push(c);
	flushSync();
	return document.querySelector<HTMLElement>('[data-testid="work-card"]')!;
}
const item = (over: Partial<WorkItem> = {}): WorkItem => ({ id: 'w1', title: 'Fix: bubble tap', state: 'running', ...over });

describe('WorkCard', () => {
	const cases: [WorkState, string][] = [
		['queued', 'Queued'],
		['running', 'Running'],
		['waiting', 'Needs you'],
		['done', 'Done'],
		['failed', 'Failed'],
		['stopped', 'Stopped']
	];
	for (const [state, text] of cases) {
		it(`pill reads "${text}" when ${state}`, () => {
			const card = show({ item: item({ state }) });
			const pill = card.querySelector('[data-testid="work-pill"]')!;
			expect(pill.textContent?.trim()).toBe(text);
			expect(pill.getAttribute('data-state')).toBe(state);
			expect(WORK_LABEL[state]).toBe(text);
		});
	}

	it('compact rows still carry the pill', () => {
		const card = show({ item: item({ state: 'waiting' }), compact: true });
		expect(card.dataset.variant).toBe('compact');
		expect(card.querySelector('[data-testid="work-pill"]')?.textContent?.trim()).toBe('Needs you');
	});

	it('calls onaction with the action value; primary is the filled pill', () => {
		const onaction = vi.fn();
		const card = show({
			item: item({
				state: 'done',
				actions: [
					{ label: 'View PR', value: 'pr', primary: true },
					{ label: 'Open folder', value: 'folder' }
				]
			}),
			onaction
		});
		const btns = [...card.querySelectorAll<HTMLButtonElement>('[data-testid="work-action"]')];
		expect(btns.map((b) => b.textContent?.trim())).toEqual(['View PR', 'Open folder']);
		expect(btns[0].className).toContain('bg-inverse');
		btns[1].click();
		btns[0].click();
		expect(onaction.mock.calls).toEqual([['folder'], ['pr']]);
	});

	it('long detail expands with More / Less and aria-expanded', () => {
		const card = show({ item: item({ detail: 'word '.repeat(80) }) });
		const detail = card.querySelector('[data-testid="work-detail"]')!;
		const more = card.querySelector<HTMLButtonElement>('[data-testid="work-more"]')!;
		expect(detail.className).toContain('line-clamp-3');
		expect(more.getAttribute('aria-expanded')).toBe('false');
		more.click();
		flushSync();
		expect(more.getAttribute('aria-expanded')).toBe('true');
		expect(more.textContent?.trim()).toBe('Less');
		expect(detail.className).not.toContain('line-clamp-3');
	});

	it('short detail has no More button', () => {
		const card = show({ item: item({ detail: 'One short line.' }) });
		expect(card.querySelector('[data-testid="work-more"]')).toBeNull();
	});

	it('renders a children body and a progress bar', () => {
		const body = createRawSnippet(() => ({ render: () => '<ul class="findings"><li>a</li></ul>' }));
		const card = show({ item: item(), progress: 0.42, children: body });
		expect(card.querySelector('.findings')).not.toBeNull();
		expect(card.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('42');
	});

	it('meta joins where · stats · elapsed; finished time is fixed', () => {
		const card = show({
			item: item({
				state: 'done',
				where: 'on first vps',
				stats: '± 11 files +439 −17',
				startedAt: '2026-11-24T10:00:00Z',
				finishedAt: '2026-11-24T10:04:05Z'
			})
		});
		expect(card.querySelector('[data-testid="work-meta"]')?.textContent?.trim()).toBe(
			'on first vps · ± 11 files +439 −17 · 4m 05s'
		);
	});

	it('running elapsed time ticks', () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-11-24T10:00:10Z'));
		const card = show({ item: item({ startedAt: '2026-11-24T10:00:00Z' }) });
		const meta = () => card.querySelector('[data-testid="work-meta"]')?.textContent?.trim();
		expect(meta()).toBe('10s');
		vi.advanceTimersByTime(3000);
		flushSync();
		expect(meta()).toBe('13s');
	});

	it('elapsedText formats', () => {
		expect(elapsedText(0)).toBe('');
		expect(elapsedText(59_000)).toBe('59s');
		expect(elapsedText(65_000)).toBe('1m 05s');
		expect(elapsedText(3_900_000)).toBe('1h 05m');
	});

	it('is a quiet bubble: no border', () => {
		const c = show({ item: item({ state: 'done' }) });
		expect(c.className).toContain('bg-bubble-bot');
		expect(c.className).not.toMatch(/border/);
	});
});
