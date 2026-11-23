import { describe, expect, it } from 'vitest';
import { buildTimeline } from './timeline';

const msg = (id: string, at: number) => ({ id, created_at: at });
const task = (id: string, at: number, status = 'failed') => ({ id, started_at: at, status });

describe('buildTimeline', () => {
	it('puts tasks without a message in time order, not after every message', () => {
		const tl = buildTimeline([msg('m1', 10), msg('m2', 100)], [task('c1', 20, 'done')]);
		expect(tl.map((x) => (x.kind === 'msg' ? x.m.id : x.kind === 'task' ? x.t.id : 'group'))).toEqual(['m1', 'c1', 'm2']);
	});

	it('folds consecutive failed tasks into one group and keeps a single failure alone', () => {
		const tl = buildTimeline(
			[msg('m1', 10), msg('m2', 100)],
			[task('c1', 20), task('c2', 30), task('c3', 40), task('c4', 110)]
		);
		expect(tl[1]).toEqual({ kind: 'failed', tasks: [task('c1', 20), task('c2', 30), task('c3', 40)] });
		expect(tl[2]).toEqual({ kind: 'msg', m: msg('m2', 100) });
		expect(tl[3]).toEqual({ kind: 'task', t: task('c4', 110) });
	});

	it('a working or done task breaks a failed run', () => {
		const tl = buildTimeline([], [task('a', 1), task('b', 2, 'running'), task('c', 3)]);
		expect(tl.map((x) => x.kind)).toEqual(['task', 'task', 'task']);
	});

	it('accepts ISO timestamps', () => {
		const tl = buildTimeline([msg('m', Date.parse('2026-11-23T12:00:00Z'))], [{ id: 't', started_at: '2026-11-23T11:00:00Z', status: 'done' }]);
		expect(tl[0]!.kind).toBe('task');
	});
});
