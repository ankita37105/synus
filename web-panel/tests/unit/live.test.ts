import { describe, it, expect, beforeEach, vi } from 'vitest';
import { live } from '$lib/state/live.svelte';
import type { StoredEvent } from '$lib/sync/types';
import type { Task } from '$lib/api/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown, threadId = 't1', createdAt = 1000 + ++seq): StoredEvent => ({
	seqId: seq,
	threadId,
	kind,
	payload,
	createdAt
});
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1',
	thread_id: 't1',
	node_id: 'n1',
	title: 'x',
	status: 'running',
	mode: 'team',
	model: 'm',
	started_at: 1,
	steps_done: 0,
	...over
});

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
});

describe('live reducer', () => {
	it('message: adds, de-dupes by id, fires hooks', () => {
		const touched = vi.fn();
		const unknown = vi.fn();
		live.hooks = { threadTouched: touched, unknownThread: unknown };
		const m = { id: 'm1', thread_id: 't1', role: 'user', content: 'hi', created_at: 1 };
		live.apply(E('message', m));
		live.apply(E('message', { ...m, content: 'hi (edited)' }));
		expect(live.messages.t1).toHaveLength(1);
		expect(live.messages.t1![0]!.content).toBe('hi (edited)');
		expect(unknown).toHaveBeenCalledTimes(1);
		expect(touched).toHaveBeenCalledTimes(2);
	});

	it('message: ignores payloads without id', () => {
		live.apply(E('message', {}));
		expect(live.messages).toEqual({});
	});

	it('delta: streams text into one assistant message, then final message replaces and stops streaming', () => {
		live.setTasks([task()]);
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'Hel' }, ''));
		live.apply(E('delta', { task_id: 'k1', message_id: 'a1', text: 'lo' }, ''));
		const m = live.messages.t1![0]!;
		expect(m.content).toBe('Hello');
		expect(m.streaming).toBe(true);
		expect(m.role).toBe('assistant');
		live.apply(E('message', { id: 'a1', thread_id: 't1', role: 'assistant', content: 'Hello!', created_at: 2 }));
		expect(live.messages.t1).toHaveLength(1);
		expect(live.messages.t1![0]).toMatchObject({ content: 'Hello!', streaming: false });
	});

	it('delta: dropped when the thread cannot be resolved', () => {
		live.apply(E('delta', { task_id: 'unknown', message_id: 'a1', text: 'x' }, ''));
		expect(live.messages).toEqual({});
	});

	it('step: upserts by step_id (running -> done) preserving order', () => {
		const s = (id: string, state: string) => ({ task_id: 'k1', step_id: id, title: id, state, elapsed_ms: 5 });
		live.apply(E('step', s('s1', 'running')));
		live.apply(E('step', s('s2', 'running')));
		live.apply(E('step', s('s1', 'done')));
		expect(live.steps.k1!.map((x) => [x.step_id, x.state])).toEqual([
			['s1', 'done'],
			['s2', 'running']
		]);
	});

	it('subagent_delta: accumulates text and keeps the goal', () => {
		const d = (state: string, text?: string, goal = 'Engine') => ({ task_id: 'k1', subagent_id: 'a1', goal, state, ...(text ? { text } : {}) });
		live.apply(E('subagent_delta', d('running')));
		live.apply(E('subagent_delta', d('running', 'one ')));
		live.apply(E('subagent_delta', d('running', 'two', '')));
		live.apply(E('subagent_delta', d('done')));
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'a2', goal: 'UI', state: 'running' }));
		expect(live.subagents.k1).toHaveLength(2);
		expect(live.subagents.k1![0]).toEqual({ id: 'a1', goal: 'Engine', state: 'done', text: 'one two' });
	});

	it('approval_request: pending once; closed by non-waiting task_update', () => {
		const a = { task_id: 'k1', approval_id: 'p1', summary: 'ok?', command: 'ls' };
		live.apply(E('approval_request', a));
		live.apply(E('approval_request', a)); // duplicate ignored
		expect(live.approvals.k1).toHaveLength(1);
		expect(live.pendingApprovals('k1')).toHaveLength(1);
		live.apply(E('task_update', task({ status: 'waiting' })));
		expect(live.pendingApprovals('k1')).toHaveLength(1);
		live.markApproval('k1', 'p1', 'approved');
		expect(live.pendingApprovals('k1')).toHaveLength(0);
		live.apply(E('approval_request', { ...a, approval_id: 'p2' }));
		live.apply(E('task_update', task({ status: 'done' })));
		expect(live.approvals.k1!.find((x) => x.approval_id === 'p2')!.status).toBe('closed');
		expect(live.approvals.k1!.find((x) => x.approval_id === 'p1')!.status).toBe('approved');
	});

	it('task_update: stores task and touches thread', () => {
		const touched = vi.fn();
		live.hooks = { threadTouched: touched };
		live.apply(E('task_update', task({ status: 'done' }), 't1', 4242));
		expect(live.tasks.k1!.status).toBe('done');
		expect(touched).toHaveBeenCalledWith('t1', 4242);
	});

	it('node_status: tracks phase + log tail (bounded) and notifies', () => {
		const node = vi.fn();
		live.hooks = { node };
		live.apply(E('node_status', { node: 'n1', phase: 'connecting' }));
		for (let i = 0; i < 100; i++) live.apply(E('node_status', { node: { id: 'n1' }, log_line: `l${i}` }));
		expect(live.progress.n1!.phase).toBe('connecting');
		expect(live.progress.n1!.log).toHaveLength(80);
		expect(live.progress.n1!.log.at(-1)).toBe('l99');
		expect(node).toHaveBeenCalledTimes(101);
	});

	it('secret_ack: records per-node outcome and notifies', () => {
		const ack = vi.fn();
		live.hooks = { secretAck: ack };
		live.apply(E('secret_ack', { secret_id: 's1', node_id: 'n1', ok: true }));
		live.apply(E('secret_ack', { secret_id: 's1', node_id: 'n2', ok: false, error: 'bad key' }));
		expect(live.acks.s1).toEqual({ n1: { ok: true }, n2: { ok: false, error: 'bad key' } });
		expect(ack).toHaveBeenCalledTimes(2);
	});

	it('applyEvents replays a stored log into the same state as live application', () => {
		const log = [
			E('step', { task_id: 'k1', step_id: 's1', title: 'a', state: 'running', elapsed_ms: 0 }),
			E('step', { task_id: 'k1', step_id: 's1', title: 'a', state: 'done', elapsed_ms: 9 }),
			E('task_update', task({ status: 'done' }))
		];
		live.applyEvents(log);
		expect(live.steps.k1![0]!.state).toBe('done');
		expect(live.tasks.k1!.status).toBe('done');
	});

	it('setTasks does not clobber a newer open live task with a stale REST snapshot', () => {
		live.apply(E('task_update', task({ status: 'running', steps_done: 3 })));
		live.setTasks([task({ status: 'queued', steps_done: 0 })]);
		expect(live.tasks.k1!.steps_done).toBe(3);
		live.setTasks([task({ status: 'done' })]);
		expect(live.tasks.k1!.status).toBe('done');
	});
});
