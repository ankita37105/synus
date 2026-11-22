// VirtualList renders only the rows in view (plus overscan) and moves the window on scroll.
// Also covers the Fleet page's pure helpers, which feed it.
import { afterEach, describe, expect, it } from 'vitest';
import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import VirtualList from './VirtualList.svelte';
import { buildRows, capacityLine, bucket } from './fleet/fleet';
import type { FleetServer, FleetTask } from '$lib/api/types';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});

const row = createRawSnippet((item: () => string, index: () => number) => ({
	render: () => `<span class="r">${item()}#${index()}</span>`
}));

function show(props: Record<string, unknown>) {
	const c = mount(VirtualList, { target: document.body, props: { children: row, ...props } as any });
	comps.push(c);
	flushSync();
	return document.querySelector<HTMLDivElement>('[data-testid="virtual-list"]')!;
}
const rendered = () => [...document.querySelectorAll('.r')].map((e) => e.textContent);

describe('VirtualList', () => {
	const items = Array.from({ length: 1000 }, (_, i) => `item${i}`);

	it('renders only the visible rows plus overscan', () => {
		const el = show({ items, itemHeight: 20, height: 100, overscan: 2 });
		// 100px / 20px = 5 rows, + 2 overscan below
		expect(rendered()).toEqual(['item0#0', 'item1#1', 'item2#2', 'item3#3', 'item4#4', 'item5#5', 'item6#6']);
		expect((el.firstElementChild as HTMLElement).style.height).toBe('20000px');
	});

	it('moves the window when scrolled and positions rows absolutely', () => {
		const el = show({ items, itemHeight: 20, height: 100, overscan: 1 });
		el.scrollTop = 2000;
		el.dispatchEvent(new Event('scroll'));
		flushSync();
		const r = rendered();
		expect(r[0]).toBe('item99#99');
		expect(r.at(-1)).toBe('item105#105');
		const first = document.querySelector<HTMLElement>('[data-index="99"]')!;
		expect(first.style.top).toBe('1980px');
		expect(document.querySelectorAll('[role="listitem"]').length).toBeLessThan(10);
	});

	it('copes with an empty list', () => {
		const el = show({ items: [], itemHeight: 20, height: 100 });
		expect(rendered()).toEqual([]);
		expect((el.firstElementChild as HTMLElement).style.height).toBe('0px');
	});

	it('falls back to the window height when the box has no measured height', () => {
		show({ items, itemHeight: 100, overscan: 0 });
		expect(rendered().length).toBe(Math.ceil(window.innerHeight / 100));
	});
});

describe('fleet helpers', () => {
	const cap = { max_runs: 24, running: 12, queued: 3, max_helpers: 64, helpers_running: 40 };
	it('writes the capacity line calmly', () => {
		expect(capacityLine(cap)).toBe('12/24 runs · 40 helpers · 3 queued');
		expect(capacityLine({ ...cap, queued: 0, helpers_running: 1 })).toBe('12/24 runs · 1 helper');
	});

	const servers: FleetServer[] = [
		{ id: 'n1', name: 'atlas', status: 'online', capacity: cap },
		{ id: 'n2', name: 'birch', status: 'online', capacity: cap }
	];
	const t = (id: string, over: Partial<FleetTask>): FleetTask => ({
		id, thread_id: `t-${id}`, project_id: 'p1', project_name: 'Shop', node_id: 'n1', title: id, status: 'running',
		agents_running: 0, agents_total: 0, needs_you: false, ...over
	});
	const tasks = [
		t('a', {}),
		t('b', { status: 'waiting', needs_you: true, node_id: 'n2' }),
		t('c', { status: 'queued', node_id: '' }),
		t('d', { status: 'done', project_id: null })
	];

	it('buckets tasks into the four filters', () => {
		expect(tasks.map(bucket)).toEqual(['working', 'needs', 'queued', 'done']);
	});

	it('groups by server with the group that needs you first', () => {
		const rows = buildRows(tasks, servers, 'server', 'all');
		const heads = rows.filter((r) => r.kind === 'head').map((r) => (r.kind === 'head' ? r.label : ''));
		expect(heads).toEqual(['birch', 'atlas', 'Waiting for a server']);
		expect(rows[0]).toMatchObject({ detail: '1 task · 1 need you' });
	});

	it('groups by project and filters', () => {
		const rows = buildRows(tasks, servers, 'project', 'done');
		expect(rows.map((r) => (r.kind === 'head' ? r.label : r.id))).toEqual(['Quick chats', 'd']);
		expect(buildRows(tasks, servers, 'server', 'all', 'n2').filter((r) => r.kind === 'task').map((r) => r.id)).toEqual(['b']);
	});
});
