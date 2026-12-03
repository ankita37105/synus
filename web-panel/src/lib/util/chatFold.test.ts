import { describe, expect, it } from 'vitest';
import { ERROR_TTL_MS, foldChat, staleFailure, type FoldRow } from './chatFold';

const row = (key: string, kind: 'user' | 'bot' | 'cycle' = 'bot', extra: Partial<FoldRow> = {}): FoldRow => ({
	key,
	user: kind === 'user',
	cycle: kind === 'cycle',
	...extra
});

describe('staleFailure', () => {
	const now = 1_800_000_000_000;
	const old = now - ERROR_TTL_MS - 1000;
	it('clears a failure older than the TTL only once the user wrote after it', () => {
		expect(staleFailure({ status: 'failed', finished_at: old / 1000 }, old + 5000, now)).toBe(true);
		// the user never got past it (latest run failed while they were away): it stays
		expect(staleFailure({ status: 'failed', finished_at: old / 1000 }, old - 5000, now)).toBe(false);
		expect(staleFailure({ status: 'failed', finished_at: old / 1000 }, 0, now)).toBe(false);
		expect(staleFailure({ status: 'failed', finished_at: (now - 60_000) / 1000 }, now, now)).toBe(false);
		expect(staleFailure({ status: 'done', finished_at: 1 }, now, now)).toBe(false);
		expect(staleFailure(undefined, now, now)).toBe(false);
	});
	it('never clears a failure without a known end time', () => {
		expect(staleFailure({ status: 'failed' }, now, now)).toBe(false);
	});
});

describe('foldChat', () => {
	it('leaves a short chat alone', () => {
		const rows = [row('u1', 'user'), row('b1'), row('u2', 'user'), row('b2')];
		expect(foldChat(rows, false, new Set()).map((e) => e.kind)).toEqual(['row', 'row', 'row', 'row']);
	});

	it('folds the head of a long chat, keeping the last turns and at least MIN_TAIL rows', () => {
		const rows: FoldRow[] = [];
		for (let i = 0; i < 20; i++) rows.push(row(`u${i}`, 'user'), row(`b${i}`));
		const out = foldChat(rows, false, new Set());
		expect(out[0]!.kind).toBe('earlier');
		const shown = out.filter((e) => e.kind === 'row');
		expect(shown.length).toBe(14);
		expect((out[0] as { rows: FoldRow[] }).rows.length).toBe(26);
		// opened: nothing folds
		expect(foldChat(rows, true, new Set()).every((e) => e.kind === 'row')).toBe(true);
	});

	it('never folds a row that hosts a working or waiting run', () => {
		const rows: FoldRow[] = [];
		for (let i = 0; i < 20; i++) rows.push(row(`u${i}`, 'user', { pinned: i === 5 }), row(`b${i}`));
		const out = foldChat(rows, false, new Set());
		expect((out[0] as { rows: FoldRow[] }).rows.length).toBe(10);
		expect(out.some((e) => e.kind === 'row' && e.key === 'u5')).toBe(true);
	});

	it('keeps the row the reader is looking at out of the fold', () => {
		const rows: FoldRow[] = [];
		for (let i = 0; i < 20; i++) rows.push(row(`u${i}`, 'user'), row(`b${i}`));
		const out = foldChat(rows, false, new Set(), { keepFrom: 'b8' });
		expect((out[0] as { rows: FoldRow[] }).rows.length).toBe(17);
	});

	it('keeps the last 3 cycles of a run and folds the rest until opened', () => {
		const rows = [row('u1', 'user'), ...Array.from({ length: 6 }, (_, i) => row(`c${i}`, 'cycle')), row('u2', 'user')];
		const out = foldChat(rows, false, new Set());
		expect(out.map((e) => e.kind)).toEqual(['row', 'cycles', 'row', 'row', 'row', 'row']);
		const folded = out[1] as { key: string; rows: FoldRow[] };
		expect(folded.rows.map((r) => r.key)).toEqual(['c0', 'c1', 'c2']);
		const opened = foldChat(rows, false, new Set([folded.key]));
		expect(opened.filter((e) => e.kind === 'row').length).toBe(8);
		// a new first row (c0 cleared) keeps the run open
		const openAll = new Set(folded.rows.map((r) => `cycles:${r.key}`));
		expect(foldChat(rows.filter((r) => r.key !== 'c0'), false, openAll).some((e) => e.kind === 'cycles')).toBe(false);
	});

	it('counts cycles per task, not per row', () => {
		const rows = [row('u1', 'user')];
		for (let i = 0; i < 5; i++) rows.push(row(`t${i}`, 'cycle', { taskId: `t${i}` }), row(`r${i}`, 'cycle', { taskId: `t${i}` }));
		const out = foldChat(rows, false, new Set());
		const shown = out.filter((e) => e.kind === 'row').map((e) => e.key);
		expect(shown).toEqual(['u1', 't2', 'r2', 't3', 'r3', 't4', 'r4']);
	});
});
