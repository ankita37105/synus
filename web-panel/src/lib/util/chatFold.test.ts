import { describe, expect, it } from 'vitest';
import { ERROR_TTL_MS, foldChat, staleFailure, type FoldRow } from './chatFold';

const row = (key: string, kind: 'user' | 'bot' | 'cycle' = 'bot'): FoldRow => ({ key, user: kind === 'user', cycle: kind === 'cycle' });

describe('staleFailure', () => {
	const now = 1_800_000_000_000;
	it('only failed runs older than the TTL', () => {
		expect(staleFailure({ status: 'failed', finished_at: (now - ERROR_TTL_MS - 1000) / 1000 }, now)).toBe(true);
		expect(staleFailure({ status: 'failed', finished_at: (now - 60_000) / 1000 }, now)).toBe(false);
		expect(staleFailure({ status: 'done', finished_at: 1 }, now)).toBe(false);
		expect(staleFailure({ status: 'failed', started_at: new Date(now - 2 * ERROR_TTL_MS).toISOString() }, now)).toBe(true);
		expect(staleFailure(undefined, now)).toBe(false);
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

	it('keeps the last 3 cycles of a run and folds the rest until opened', () => {
		const rows = [row('u1', 'user'), ...Array.from({ length: 6 }, (_, i) => row(`c${i}`, 'cycle')), row('u2', 'user')];
		const out = foldChat(rows, false, new Set());
		expect(out.map((e) => e.kind)).toEqual(['row', 'cycles', 'row', 'row', 'row', 'row']);
		const folded = out[1] as { key: string; rows: FoldRow[] };
		expect(folded.rows.map((r) => r.key)).toEqual(['c0', 'c1', 'c2']);
		const opened = foldChat(rows, false, new Set([folded.key]));
		expect(opened.filter((e) => e.kind === 'row').length).toBe(8);
	});
});
