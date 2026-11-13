import { describe, it, expect, beforeEach } from 'vitest';
import { live } from '$lib/state/live.svelte';
import type { StoredEvent } from '$lib/sync/types';
import type { Message, Task } from '$lib/api/types';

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
const msg = (over: Partial<Message> = {}): Message => ({ id: 'a1', thread_id: 't1', role: 'assistant', content: '', task_id: 'k1', created_at: 5, ...over });
const reply = () => live.messages.t1?.find((m) => m.id === 'a1');

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
	live.apply(E('task_update', task()));
});

describe('delta reset', () => {
	it('drops the partial text of that message and keeps streaming', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'Half an ans' }));
		expect(reply()?.content).toBe('Half an ans');
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: '', reset: true }));
		expect(reply()?.content).toBe('');
		expect(reply()?.streaming).toBe(true);
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'A full ' }));
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'answer.' }));
		expect(reply()?.content).toBe('A full answer.');
	});

	it('a reset that carries text replaces the content with it', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'old' }));
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'new', reset: true }));
		expect(reply()?.content).toBe('new');
	});

	it('only touches the named message', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a0', text: 'keep me' }));
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'drop me' }));
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: '', reset: true }));
		expect(live.messages.t1?.find((m) => m.id === 'a0')?.content).toBe('keep me');
	});

	it('an empty reset for an unknown message adds nothing', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'zz', text: '', reset: true }));
		expect(live.messages.t1 ?? []).toHaveLength(0);
	});
});

describe('a task that ends leaves no stuck cursor', () => {
	for (const status of ['failed', 'stopped'] as const) {
		it(`task_update ${status} clears streaming on that task's replies`, () => {
			live.apply(E('task_update', task({ id: 'k2' })));
			live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'partial' }));
			live.apply(E('delta', { task_id: 'k2', message_id: 'b1', text: 'other task' }));
			expect(reply()?.streaming).toBe(true);
			live.apply(E('task_update', task({ status, finished_at: 9 })));
			expect(reply()?.streaming).toBe(false);
			expect(reply()?.content).toBe('partial');
			// another task's reply is untouched
			expect(live.messages.t1?.find((m) => m.id === 'b1')?.streaming).toBe(true);
		});
	}

	it('a REST snapshot of the ended task clears streaming too', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'partial' }));
		live.setTasks([task({ status: 'failed', finished_at: 9 })]);
		expect(reply()?.streaming).toBe(false);
	});
});

describe('mergeMessages', () => {
	it('keeps the live text while the task is really still streaming', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'live text so far' }));
		live.mergeMessages('t1', [msg({ content: 'live' })]);
		expect(reply()?.content).toBe('live text so far');
		expect(reply()?.streaming).toBe(true);
	});

	it('replaces a stale streaming message (its task ended) with the hub copy', () => {
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'cut off mid' }));
		// the task ended without this client seeing the event: only the tasks map knows
		live.tasks.k1 = task({ status: 'failed' });
		live.mergeMessages('t1', [msg({ content: 'cut off mid-sentence, saved by the hub' })]);
		expect(reply()?.content).toBe('cut off mid-sentence, saved by the hub');
		expect(reply()?.streaming).toBe(false);
	});

	it('with no known task, the longer hub copy wins', () => {
		live.reset();
		live.apply(E('delta', { task_id: 'gone', message_id: 'a1', text: 'abc' }));
		live.mergeMessages('t1', [msg({ task_id: 'gone', content: 'abcdef' })]);
		expect(reply()?.content).toBe('abcdef');
		expect(reply()?.streaming).toBe(false);
	});
});
