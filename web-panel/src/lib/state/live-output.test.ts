import { describe, expect, it, beforeEach } from 'vitest';
import { LIVE_OUTPUT_MAX, appendLiveOutput, live } from '$lib/state/live.svelte';
import type { StoredEvent } from '$lib/sync/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown, seqId = ++seq): StoredEvent => ({ seqId, threadId: 't1', kind, payload, createdAt: 1000 + seq });
// live output is ephemeral: seq_id 0
const out = (text: string, step_id = 's1', task_id = 'k1') => E('step_output', { task_id, step_id, text }, 0);
const step = (state: 'running' | 'done' | 'error', extra: object = {}) =>
	E('step', { task_id: 'k1', step_id: 's1', title: 'npm install', state, tool: 'terminal', detail: '{"command":"npm install"}', elapsed_ms: 0, ...extra });

describe('step_output live events', () => {
	beforeEach(() => {
		live.steps['k1'] = [];
	});

	it('appends deltas to the running step', () => {
		live.apply(step('running'));
		live.apply(out('added 1 package\n'));
		live.apply(out('added 2 packages\n'));
		expect(live.steps['k1']![0]!.live).toBe('added 1 package\nadded 2 packages\n');
	});

	it('the end event replaces the live text with the final output', () => {
		live.apply(step('running'));
		live.apply(out('partial\n'));
		live.apply(step('done', { result: 'added 300 packages', elapsed_ms: 120000 }));
		const s = live.steps['k1']![0]!;
		expect(s.live).toBeUndefined();
		expect(s.result).toBe('added 300 packages');
	});

	it('ignores output for unknown, finished or other steps', () => {
		live.apply(out('orphan\n'));
		expect(live.steps['k1']).toEqual([]);
		live.apply(step('running'));
		live.apply(out('x\n', 'other'));
		live.apply(out('y\n', 's1', 'k2'));
		live.apply(step('done'));
		live.apply(out('late\n'));
		expect(live.steps['k1']![0]!.live).toBeUndefined();
	});

	it('keeps only the newest LIVE_OUTPUT_MAX chars', () => {
		let s = '';
		for (let i = 0; i < 20000; i++) s = appendLiveOutput(s, `line ${i}\n`);
		expect(s.length).toBeLessThanOrEqual(LIVE_OUTPUT_MAX);
		expect(s.endsWith('line 19999\n')).toBe(true);
		expect(s.startsWith('line ')).toBe(true); // cut on a line boundary
	});
});
