// Inbox mapping and the board helpers (no DOM).
import { describe, expect, it } from 'vitest';
import { inboxSections, inboxHref, dismissIds } from '$lib/util/inbox';
import { groupByDay, reasonError, dayLabel } from '$lib/components/board/boardUtil';
import { itemsOf, upsertItem } from '$lib/state/board.svelte';
import type { BoardItem, InboxItem, WorkLogEntry } from '$lib/api/board';

const inb = (id: string, kind: InboxItem['kind'], at: number, over: Partial<InboxItem> = {}): InboxItem => ({
	id, kind, title: id, text: '', bot_id: '', thread_id: '', task_id: '', item_id: '', at, ...over
});

describe('inboxSections', () => {
	it('groups by kind in a fixed order, newest first, and drops empty sections', () => {
		const s = inboxSections([
			inb('r1', 'routine_result', 5),
			inb('b1', 'blocked', 1),
			inb('b2', 'blocked', 9),
			inb('a1', 'approval', 3)
		]);
		expect(s.map((x) => x.kind)).toEqual(['approval', 'blocked', 'routine_result']);
		expect(s[1]!.items.map((i) => i.id)).toEqual(['b2', 'b1']);
		expect(s[0]!.testid).toBe('inbox-approvals');
	});
	it('is empty for no items', () => expect(inboxSections([])).toEqual([]));
	it('links to the chat when there is one', () => {
		expect(inboxHref(inb('x', 'failed_run', 1, { thread_id: 't1' }))).toBe('/chat/t1');
		expect(inboxHref(inb('y', 'blocked', 1))).toBe('');
	});
});

describe('dismissIds', () => {
	it('covers every run behind a collapsed row and never approvals or blocked items', () => {
		const ids = dismissIds([
			inb('failed:b', 'failed_run', 2, { ids: ['failed:b', 'failed:a'], count: 2, dismissable: true }),
			inb('result:r', 'routine_result', 1, { dismissable: true }),
			inb('approval:x', 'approval', 3, { dismissable: false }),
			inb('blocked:y', 'blocked', 3)
		]);
		expect(ids).toEqual(['failed:b', 'failed:a', 'result:r']);
	});
});

describe('board helpers', () => {
	it('requires a reason only for Blocked', () => {
		expect(reasonError('blocked', '  ')).not.toBe('');
		expect(reasonError('blocked', 'why')).toBe('');
		expect(reasonError('done', '')).toBe('');
	});
	const it_ = (id: string, status: BoardItem['status'], sort: number): BoardItem => ({
		id, board_id: 'b', title: id, status, assignee_bot_id: '', blocked_reason: '', ref: '', sort, created_at: sort, updated_at: sort
	});
	it('itemsOf filters by status and orders by sort', () => {
		const l = [it_('a', 'todo', 2), it_('b', 'todo', 1), it_('c', 'done', 0)];
		expect(itemsOf(l, 'todo').map((i) => i.id)).toEqual(['b', 'a']);
	});
	it('upsertItem replaces by id and appends new ones', () => {
		const l = [it_('a', 'todo', 1)];
		expect(upsertItem(l, it_('a', 'done', 1))[0]!.status).toBe('done');
		expect(upsertItem(l, it_('z', 'todo', 2))).toHaveLength(2);
	});
	it('groups the work log by day, keeping order', () => {
		const now = new Date(2026, 10, 24, 15, 0).getTime();
		const at = (d: number, h: number) => Math.floor(new Date(2026, 10, 24 - d, h).getTime() / 1000);
		const e = (id: string, a: number): WorkLogEntry => ({ id, kind: 'task', title: id, status: 'done', summary: '', at: a, thread_id: '', task_id: '' });
		const g = groupByDay([e('1', at(0, 12)), e('2', at(0, 9)), e('3', at(1, 20))], now);
		expect(g.map((x) => x.day)).toEqual(['Today', 'Yesterday']);
		expect(g[0]!.entries).toHaveLength(2);
		expect(dayLabel(at(0, 1), now)).toBe('Today');
	});
});
