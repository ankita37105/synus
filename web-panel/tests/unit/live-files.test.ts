import { describe, it, expect, beforeEach } from 'vitest';
import { live } from '$lib/state/live.svelte';
import type { StoredEvent } from '$lib/sync/types';
import type { Task } from '$lib/api/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown, threadId = 't1'): StoredEvent => ({
	seqId: ++seq,
	threadId,
	kind,
	payload,
	createdAt: 1000 + seq
});
const task = (): Task => ({
	id: 'k1',
	thread_id: 't1',
	node_id: 'cloud',
	title: 'x',
	status: 'running',
	mode: 'fast',
	model: 'm',
	started_at: 1,
	steps_done: 0
});

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
});

describe('live files', () => {
	it('file event: groups by task, de-dupes, remembers the thread, can be removed', () => {
		live.apply(E('task_update', task()));
		const f = { id: 'f1', name: 'report.docx', mime: 'x', size: 10, created_at: 1 };
		live.apply(E('file', { task_id: 'k1', file: f }));
		live.apply(E('file', { task_id: 'k1', file: { ...f, size: 11 } }));
		expect(live.files['k1']).toHaveLength(1);
		expect(live.files['k1']![0]).toMatchObject({ size: 11, thread_id: 't1', task_id: 'k1' });
		expect(live.filesOfThread('t1').map((x) => x.id)).toEqual(['f1']);
		live.removeFile('f1');
		expect(live.files['k1']).toEqual([]);
	});

	it('a malformed file event is ignored', () => {
		live.apply(E('file', { task_id: 'k1' }));
		expect(live.files).toEqual({});
	});

	it('mergeFiles adds agent files from the REST list and skips plain uploads', () => {
		live.mergeFiles([
			{ id: 'a', name: 'a.pdf', mime: 'application/pdf', size: 1, created_at: 1, task_id: 'k9', thread_id: 't1' },
			{ id: 'b', name: 'b.txt', mime: 'text/plain', size: 1, created_at: 1, thread_id: 't1' }
		]);
		expect(Object.keys(live.files)).toEqual(['k9']);
	});
});
