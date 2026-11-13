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
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'cloud', title: 'x', status: 'running', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, ...over
});
const d = (over: Record<string, unknown>) => E('delta', { task_id: 'k1', message_id: 'a1', text: '', ...over });
const reply = () => live.messages.t1?.find((m) => m.id === 'a1');

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
	live.apply(E('task_update', task()));
});

describe('empty replies', () => {
	it('reset with no text drops the placeholder bubble', () => {
		live.apply(d({ text: 'partial' }));
		live.apply(d({ reset: true }));
		expect(reply()).toBeUndefined();
	});

	it('reset keeps a bubble that has a persisted copy (not streaming)', () => {
		live.apply(E('message', { id: 'a1', thread_id: 't1', role: 'assistant', content: 'saved', task_id: 'k1', created_at: 5 }));
		live.apply(d({ reset: true }));
		expect(reply()?.content).toBe('');
		expect(reply()?.streaming).toBe(true);
	});

	it.each(['done', 'failed', 'stopped'] as const)('a %s task removes its empty streaming bubble', (status) => {
		live.apply(d({ channel: 'thinking', text: 'hmm' }));
		expect(reply()?.streaming).toBe(true);
		live.apply(E('task_update', task({ status })));
		expect(reply()).toBeUndefined();
		expect(live.thinking.a1).toBeUndefined();
	});

	it('a terminal event keeps a reply that has text and stops its cursor', () => {
		live.apply(d({ text: 'Hello' }));
		live.apply(E('task_update', task({ status: 'done' })));
		expect(reply()?.content).toBe('Hello');
		expect(reply()?.streaming).toBe(false);
	});

	it('replayed deltas of an ended task do not resurrect an empty bubble', () => {
		live.apply(E('task_update', task({ status: 'failed', error: 'boom' })));
		live.apply(d({ channel: 'thinking', text: 'late' }));
		live.apply(d({ text: '' }));
		live.apply(d({ reset: true }));
		expect(reply()).toBeUndefined();
	});

	it('replaying the whole stream ends with no empty bubble', () => {
		live.reset();
		seq = 0;
		live.applyEvents([
			E('task_update', task()),
			d({ text: 'x' }),
			d({ reset: true }),
			d({ channel: 'thinking', text: 'a' }),
			E('task_update', task({ status: 'failed' }))
		]);
		expect(live.messages.t1 ?? []).toEqual([]);
	});
});

describe('thinking channel', () => {
	it('accumulates without touching the answer, and a bubble exists while only thinking', () => {
		live.apply(d({ channel: 'thinking', text: 'Let me ' }));
		live.apply(d({ channel: 'thinking', text: 'think.' }));
		expect(live.thinking.a1).toBe('Let me think.');
		expect(reply()?.content).toBe('');
		expect(reply()?.streaming).toBe(true);
		live.apply(d({ text: 'Answer' }));
		expect(reply()?.content).toBe('Answer');
		expect(live.thinking.a1).toBe('Let me think.');
	});

	it('reset clears the thinking trace too', () => {
		live.apply(d({ channel: 'thinking', text: 'a' }));
		live.apply(d({ text: 'b' }));
		live.apply(d({ reset: true }));
		expect(live.thinking.a1).toBeUndefined();
		expect(reply()).toBeUndefined();
	});

	it('normal deltas are unaffected', () => {
		live.apply(d({ text: 'one ' }));
		live.apply(d({ text: 'two' }));
		expect(reply()?.content).toBe('one two');
		expect(live.thinking.a1).toBeUndefined();
	});

	it('an empty first delta creates nothing, and the next delta with text still starts the bubble', () => {
		live.apply(d({ text: '' }));
		expect(reply()).toBeUndefined();
		live.apply(d({ text: 'Hi' }));
		expect(reply()?.content).toBe('Hi');
		expect(reply()?.streaming).toBe(true);
		live.apply(E('task_update', task({ status: 'done' })));
		expect(reply()?.content).toBe('Hi');
	});
});
