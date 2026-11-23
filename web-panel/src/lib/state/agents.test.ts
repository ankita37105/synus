import { describe, it, expect, beforeEach, vi } from 'vitest';
import { agents, agentsPanel, MAX_OUTPUT, MAX_STEPS } from '$lib/state/agents.svelte';
import { live } from '$lib/state/live.svelte';
import { toast } from '$lib/state/toast.svelte';
import { api, ApiError } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';
import type { SubAgent, Task } from '$lib/api/types';
import { registerAgentsMock, runAgentsDemo, SEO_AGENTS, type AgentsMockCtx, type TaskGate } from '$lib/api/mock/agents';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown, threadId = 't1'): StoredEvent => ({
	seqId: ++seq,
	threadId,
	kind,
	payload,
	createdAt: 1000 + seq
});
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1',
	thread_id: 't1',
	node_id: 'n1',
	title: 'Do the SEO for abc.com',
	status: 'running',
	mode: 'fast',
	model: 'm',
	started_at: 1,
	steps_done: 0,
	...over
});
const agent = (over: Partial<SubAgent> = {}): SubAgent => ({
	id: 'a1',
	task_id: 'k1',
	parent_id: null,
	kind: 'hermes',
	name: 'Agent 1',
	role: 'leaf',
	goal: 'Crawl',
	status: 'running',
	current_step: '',
	steps: [],
	started_at: 5,
	ended_at: null,
	tokens_in: 0,
	tokens_out: 0,
	model: 'm',
	summary: '',
	output: '',
	files: [],
	pending_approval: null,
	retry_of: null,
	attempt: 1,
	user_spawned: false,
	can: ['message', 'pause', 'stop'],
	...over
});
const spawned = (a: Partial<SubAgent> = {}) => E('agent_spawned', { task_id: 'k1', agent: agent(a) });

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
	live.apply(E('task_update', task()));
});

describe('agents reducer', () => {
	it('agent_spawned adds rows in spawn order; summary counts and sums', () => {
		live.apply(spawned({ id: 'a1', tokens_in: 100, tokens_out: 10, cost_usd: 0.01 }));
		live.apply(spawned({ id: 'a2', name: 'Agent 2', status: 'queued', tokens_in: 50, cost_usd: 0.02 }));
		expect(agents.list('k1').map((a) => a.id)).toEqual(['a1', 'a2']);
		const s = agents.summary('k1');
		expect(s).toMatchObject({ total: 2, running: 1, queued: 1, tokens_in: 150, tokens_out: 10 });
		expect(s.cost_usd).toBeCloseTo(0.03);
		expect(agents.get('k1', 'a2')?.name).toBe('Agent 2');
	});

	it('agent_updated for an unknown agent creates a minimal row; patches merge', () => {
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'x9', patch: { status: 'running', current_step: 'Fetching' } }));
		const a = agents.get('k1', 'x9');
		expect(a).toMatchObject({ id: 'x9', name: 'Agent 1', status: 'running', current_step: 'Fetching', kind: 'hermes', steps: [] });
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'x9', patch: { tokens_in: 42, id: 'evil', task_id: 'other' } }));
		expect(agents.get('k1', 'x9')).toMatchObject({ id: 'x9', task_id: 'k1', tokens_in: 42, current_step: 'Fetching' });
	});

	it('rejects bad ids', () => {
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'bad id/../', patch: { status: 'running' } }));
		live.apply(E('agent_spawned', { task_id: 'k1', agent: agent({ id: '' }) }));
		expect(agents.list('k1')).toEqual([]);
	});

	it('agent_step upserts by step_id, tracks current_step, caps at 200', () => {
		live.apply(spawned());
		const st = (id: string, state: 'running' | 'done', title = `Step ${id}`) =>
			E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: id, title, state, tool: 'web_fetch', started_at: 1, elapsed_ms: 0 } });
		live.apply(st('s1', 'running'));
		expect(agents.get('k1', 'a1')?.current_step).toBe('Step s1');
		live.apply(st('s1', 'done'));
		const a = agents.get('k1', 'a1')!;
		expect(a.steps).toHaveLength(1);
		expect(a.steps[0]?.state).toBe('done');
		expect(a.current_step).toBe('');
		for (let i = 0; i < MAX_STEPS + 20; i++) live.apply(st(`n${i}`, 'done'));
		const b = agents.get('k1', 'a1')!;
		expect(b.steps).toHaveLength(MAX_STEPS);
		expect(b.steps[b.steps.length - 1]?.step_id).toBe(`n${MAX_STEPS + 19}`);
	});

	it('agent_message: agent text goes to output (capped) and the log; user and system lines only to the log', () => {
		live.apply(spawned());
		const msg = (role: string, text: string) => E('agent_message', { task_id: 'k1', agent_id: 'a1', line: { role, text, at: 9 } });
		live.apply(msg('agent', 'Hello '));
		live.apply(msg('agent', 'world'));
		live.apply(msg('user', 'focus on /blog'));
		live.apply(msg('system', 'Paused by you'));
		expect(agents.get('k1', 'a1')?.output).toBe('Hello world');
		expect(agents.log('k1', 'a1').map((l) => [l.role, l.text])).toEqual([
			['agent', 'Hello world'],
			['user', 'focus on /blog'],
			['system', 'Paused by you']
		]);
		live.apply(msg('agent', 'x'.repeat(MAX_OUTPUT + 10)));
		const out = agents.get('k1', 'a1')!.output;
		expect(out.length).toBe(MAX_OUTPUT);
		expect(out.endsWith('x')).toBe(true);
		for (let i = 0; i < 520; i++) live.apply(msg('user', `m${i}`));
		expect(agents.log('k1', 'a1')).toHaveLength(500);
	});

	it('agent_finished sets the final state; Retry only while the task is open', () => {
		live.apply(spawned());
		live.apply(E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: 's1', title: 'T', state: 'running', started_at: 1, elapsed_ms: 0 } }));
		live.apply(
			E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'failed', summary: '', error: 'timeout', ended_at: 77, tokens_in: 9, tokens_out: 3, cost_usd: 0.5, files: [{ path: 'seo/a.md', action: 'written' }] })
		);
		const a = agents.get('k1', 'a1')!;
		expect(a).toMatchObject({ status: 'failed', error: 'timeout', ended_at: 77, tokens_in: 9, cost_usd: 0.5, current_step: '', can: ['retry'] });
		expect(a.steps[0]?.state).toBe('error');
		expect(a.files).toEqual([{ path: 'seo/a.md', action: 'written' }]);
		// a late update never revives a final agent
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'a1', patch: { status: 'running' } }));
		expect(agents.get('k1', 'a1')?.status).toBe('failed');
		live.apply(E('task_update', task({ status: 'done' })));
		expect(agents.get('k1', 'a1')?.can).toEqual([]);
	});

	it('legacy subagent_delta creates a row, and is ignored once agent_* events name the agent', () => {
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'old', goal: 'Legacy', state: 'running', text: 'hi ' }));
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'old', goal: 'Legacy', state: 'done', text: 'bye' }));
		expect(agents.get('k1', 'old')).toMatchObject({ goal: 'Legacy', status: 'done', output: 'hi bye', can: [] });
		expect(live.subagents.k1?.[0]?.text).toBe('hi bye'); // the legacy map stays for PlanLanes
		live.apply(spawned({ id: 'a2', goal: 'New' }));
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'a2', goal: 'New', state: 'error', text: 'dup' }));
		expect(agents.get('k1', 'a2')).toMatchObject({ status: 'running', output: '' });
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'e', goal: 'E', state: 'error' }));
		expect(agents.get('k1', 'e')?.status).toBe('failed');
	});

	it('delegated child tasks appear as kind:"task" rows with stop only', () => {
		live.apply(E('task_update', task({ id: 'c1', parent_task_id: 'k1', title: 'Check staging', started_at: 3 })));
		live.apply(E('step', { task_id: 'c1', step_id: 'x', title: 'Checking disk', state: 'running', elapsed_ms: 0 }));
		const r = agents.get('k1', 'c1')!;
		expect(r).toMatchObject({ kind: 'task', name: 'Check staging', status: 'running', current_step: 'Checking disk', can: ['stop'] });
		expect(r.steps).toHaveLength(1);
		live.apply(E('task_update', task({ id: 'c1', parent_task_id: 'k1', title: 'Check staging', status: 'done' })));
		expect(agents.get('k1', 'c1')).toMatchObject({ status: 'done', can: [] });
	});

	it('filters, needsUser, approvalFor and tasksWithAgents', () => {
		live.apply(spawned({ id: 'a1' }));
		live.apply(spawned({ id: 'a2', status: 'done' }));
		live.apply(spawned({ id: 'a3', status: 'stopped' }));
		live.apply(spawned({ id: 'a4', status: 'paused' }));
		live.apply(E('approval_request', { task_id: 'k1', approval_id: 'ap1', summary: 'Submit sitemap?', agent_id: 'a1' }));
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'a1', patch: { status: 'waiting', pending_approval: 'ap1' } }));
		expect(live.approvals.k1?.[0]?.agent_id).toBe('a1');
		expect(agents.list('k1', 'active').map((a) => a.id)).toEqual(['a1', 'a4']);
		expect(agents.list('k1', 'needs_you').map((a) => a.id)).toEqual(['a1']);
		expect(agents.list('k1', 'done').map((a) => a.id)).toEqual(['a2']);
		expect(agents.list('k1', 'failed').map((a) => a.id)).toEqual(['a3']);
		expect(agents.needsUser('k1').map((a) => a.id)).toEqual(['a1']);
		expect(agents.approvalFor('k1', 'a1')?.approval_id).toBe('ap1');
		expect(agents.approvalFor('k1', 'a2')).toBeUndefined();
		live.apply(E('task_update', task({ id: 'k2', started_at: 50 })));
		live.apply(E('agent_spawned', { task_id: 'k2', agent: agent({ id: 'b1', task_id: 'k2' }) }));
		live.apply(E('agent_spawned', { task_id: 'k9', agent: agent({ id: 'z', task_id: 'k9' }) }, 'other'));
		expect(agents.tasksWithAgents('t1')).toEqual(['k2', 'k1']);
		expect(agents.tasksWithAgents('other')).toEqual(['k9']);
	});

	it('live.reset clears the agents too', () => {
		live.apply(spawned());
		agentsPanel.show('k1', 'a1');
		live.reset();
		expect(agents.list('k1')).toEqual([]);
		expect(agentsPanel.open).toBe(false);
	});
});

describe('agents.load', () => {
	it('merges GET with what events gave and marks unsupported tasks', async () => {
		live.apply(spawned({ id: 'a1' }));
		live.apply(E('agent_message', { task_id: 'k1', agent_id: 'a1', line: { role: 'agent', text: 'streamed', at: 1 } }));
		live.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'done', summary: 'ok', ended_at: 9, tokens_in: 1, tokens_out: 1, files: [] }));
		vi.spyOn(api, 'agents').mockResolvedValue({
			agents: [agent({ id: 'a1', status: 'running', output: '' }), agent({ id: 'a2', name: '', status: 'queued' })],
			supported: true,
			all_paused: true
		});
		await agents.load('k1');
		expect(agents.get('k1', 'a1')).toMatchObject({ status: 'done', output: 'streamed' });
		expect(agents.get('k1', 'a2')).toMatchObject({ status: 'queued', name: 'Agent 2' });
		expect(agents.allPaused.k1).toBe(true);
		expect(agents.supported.k1).toBe(true);
		// the legacy event for a GET-known agent is ignored
		live.apply(E('subagent_delta', { task_id: 'k1', subagent_id: 'a2', goal: 'g', state: 'error' }));
		expect(agents.get('k1', 'a2')?.status).toBe('queued');

		vi.spyOn(api, 'agents').mockResolvedValue({ agents: [], supported: false, all_paused: false });
		await agents.load('k2');
		expect(agents.supported.k2).toBe(false);
		vi.spyOn(api, 'agents').mockRejectedValue(new ApiError(409, 'not_supported', 'no'));
		await agents.load('k3');
		expect(agents.supported.k3).toBe(false);
		vi.spyOn(api, 'agents').mockRejectedValue(new Error('offline'));
		await expect(agents.load('k4')).resolves.toBeUndefined();
	});
});

describe('agents controls', () => {
	it('message: validates, sets busy while in flight, warns on rejected', async () => {
		live.apply(spawned());
		const push = vi.spyOn(toast, 'push');
		let release: (v: { status: 'queued' | 'rejected' }) => void = () => {};
		const call = vi.spyOn(api, 'messageAgent').mockImplementation(() => new Promise((r) => (release = r)));
		expect(await agents.message('k1', 'a1', '   ')).toBe(false);
		expect(call).not.toHaveBeenCalled();
		const p = agents.message('k1', 'a1', ' focus on /blog ');
		expect(agents.busy['k1/a1']).toBe('message');
		release({ status: 'queued' });
		expect(await p).toBe(true);
		expect(call).toHaveBeenCalledWith('k1', 'a1', 'focus on /blog');
		expect(agents.busy['k1/a1']).toBeUndefined();
		call.mockResolvedValue({ status: 'rejected' });
		expect(await agents.message('k1', 'a1', 'hi')).toBe(false);
		expect(push).toHaveBeenLastCalledWith('warn', expect.stringContaining('not taking messages'));
		expect(await agents.message('k1', 'a1', 'x'.repeat(16385))).toBe(false);
	});

	it('pause/resume/stop call the agent routes; errors toast and return false', async () => {
		live.apply(spawned());
		const pause = vi.spyOn(api, 'pauseAgent').mockResolvedValue(undefined);
		const resume = vi.spyOn(api, 'resumeAgent').mockResolvedValue(undefined);
		const stop = vi.spyOn(api, 'stopAgent').mockRejectedValue(new ApiError(409, 'agent_finished', 'This agent has already finished.'));
		const err = vi.spyOn(toast, 'err');
		expect(await agents.pause('k1', 'a1')).toBe(true);
		expect(await agents.resume('k1', 'a1')).toBe(true);
		expect(await agents.stop('k1', 'a1')).toBe(false);
		expect(pause).toHaveBeenCalledWith('k1', 'a1');
		expect(resume).toHaveBeenCalledWith('k1', 'a1');
		expect(stop).toHaveBeenCalledWith('k1', 'a1');
		expect(err).toHaveBeenCalled();
	});

	it('stop on a delegated child task stops that task; it cannot be paused or retried', async () => {
		live.apply(E('task_update', task({ id: 'c1', parent_task_id: 'k1' })));
		const stopTask = vi.spyOn(api, 'stopTask').mockResolvedValue(undefined);
		const pause = vi.spyOn(api, 'pauseAgent');
		expect(await agents.stop('k1', 'c1')).toBe(true);
		expect(stopTask).toHaveBeenCalledWith('c1');
		expect(await agents.pause('k1', 'c1')).toBe(false);
		expect(pause).not.toHaveBeenCalled();
		expect(await agents.retry('k1', 'c1')).toBeNull();
	});

	it('spawn and retry validate, drop empty fields and adopt the new agent', async () => {
		const spawn = vi.spyOn(api, 'spawnAgent').mockResolvedValue({ agent: agent({ id: 'n1', name: 'Agent 1', user_spawned: true }) });
		expect(await agents.spawn('k1', { goal: '  ' })).toBeNull();
		expect(await agents.spawn('k1', { goal: 'x', model: 'bad model!' })).toBeNull();
		expect(spawn).not.toHaveBeenCalled();
		const a = await agents.spawn('k1', { goal: ' Write FAQ ', name: '', model: 'gpt-4o' });
		expect(spawn).toHaveBeenCalledWith('k1', { goal: 'Write FAQ', model: 'gpt-4o' });
		expect(a?.id).toBe('n1');
		expect(agents.get('k1', 'n1')?.user_spawned).toBe(true);
		const retry = vi.spyOn(api, 'retryAgent').mockResolvedValue({ agent: agent({ id: 'n2', retry_of: 'n1', attempt: 2 }) });
		const r = await agents.retry('k1', 'n1', { goal: 'Write FAQ v2' });
		expect(retry).toHaveBeenCalledWith('k1', 'n1', { goal: 'Write FAQ v2' });
		expect(r).toMatchObject({ id: 'n2', retry_of: 'n1', attempt: 2 });
		expect(agents.list('k1').map((x) => x.id)).toEqual(['n1', 'n2']);
	});

	it('pause all / resume all / stop all', async () => {
		live.apply(spawned());
		live.apply(E('task_update', task({ id: 'c1', parent_task_id: 'k1' })));
		vi.spyOn(api, 'pauseAllAgents').mockResolvedValue(undefined);
		vi.spyOn(api, 'resumeAllAgents').mockResolvedValue(undefined);
		const stopAll = vi.spyOn(api, 'stopAllAgents').mockResolvedValue(undefined);
		const stopTask = vi.spyOn(api, 'stopTask').mockResolvedValue(undefined);
		expect(await agents.pauseAll('k1')).toBe(true);
		expect(agents.allPaused.k1).toBe(true);
		expect(await agents.resumeAll('k1')).toBe(true);
		expect(agents.allPaused.k1).toBe(false);
		expect(await agents.stopAll('k1')).toBe(true);
		expect(stopAll).toHaveBeenCalledWith('k1');
		expect(stopTask).toHaveBeenCalledWith('c1');
	});

	it('answer: approve, deny and clarify replies go through respond and settle the card', async () => {
		live.apply(E('approval_request', { task_id: 'k1', approval_id: 'ap1', summary: 'Submit?', agent_id: 'a1' }));
		live.apply(E('clarify_request', { task_id: 'k1', clarify_id: 'cl1', question: 'Which domain?', agent_id: 'a1' }));
		const respond = vi.spyOn(api, 'respond').mockResolvedValue(undefined);
		expect(await agents.answer('k1', 'ap1', 'once')).toBe(true);
		expect(respond).toHaveBeenLastCalledWith('k1', { approval_id: 'ap1', decision: 'approve', choice: 'once' });
		expect(live.approvals.k1?.find((a) => a.approval_id === 'ap1')?.status).toBe('approved');
		expect(await agents.answer('k1', 'cl1', 'once', 'abc.com')).toBe(true);
		expect(respond).toHaveBeenLastCalledWith('k1', { approval_id: 'cl1', decision: 'answer', text: 'abc.com' });
		expect(live.approvals.k1?.find((a) => a.approval_id === 'cl1')?.status).toBe('closed');
		live.apply(E('approval_request', { task_id: 'k1', approval_id: 'ap2', summary: 'Again?' }));
		expect(await agents.answer('k1', 'ap2', 'deny')).toBe(true);
		expect(respond).toHaveBeenLastCalledWith('k1', { approval_id: 'ap2', decision: 'deny', choice: 'deny' });
	});
});

describe('agentsPanel', () => {
	it('show / select / full / close', () => {
		agentsPanel.show('k1');
		expect(agentsPanel).toMatchObject({ open: true, taskId: 'k1', selectedId: null });
		agentsPanel.filter = 'done';
		agentsPanel.select('a1');
		expect(agentsPanel.selectedId).toBe('a1');
		agentsPanel.show('k1', 'a2');
		expect(agentsPanel).toMatchObject({ selectedId: 'a2', filter: 'done' });
		agentsPanel.show('k2');
		expect(agentsPanel.filter).toBe('all');
		agentsPanel.close();
		agentsPanel.setFull(true);
		expect(agentsPanel).toMatchObject({ open: true, full: true });
		agentsPanel.close();
		expect(agentsPanel).toMatchObject({ open: false, full: false, selectedId: null });
	});
});

describe('SEO demo mock', () => {
	type H = (a: { uid: string; body: Record<string, unknown>; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
	const routes: { method: string; re: RegExp; h: H }[] = [];
	const json = (status: number, body?: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status });
	const fail = (status: number, code: string, message: string) => json(status, { error: { code, message } });
	let emitted: StoredEvent[] = [];
	const emit = (_uid: string, kind: StoredEvent['kind'], payload: unknown, threadId?: string) => {
		const ev = E(kind, JSON.parse(JSON.stringify(payload)), threadId ?? 't1');
		emitted.push(ev);
		live.apply(ev);
	};
	let nid = 0;
	const base: AgentsMockCtx = registerAgentsMock({
		route: (method, path, h) => routes.push({ method, re: new RegExp(`^${path}$`), h: h as H }),
		json,
		fail,
		emit,
		wait: async () => true,
		getTask: () => undefined,
		addFile: (_uid, f) => ({ id: `fil_${++nid}`, name: f.name, mime: f.mime, size: f.content.length, created_at: 1, task_id: f.task_id, thread_id: f.thread_id }),
		startTask: (uid, threadId, title) => {
			const t = { ...task({ id: `fu${++nid}`, thread_id: threadId, title }), user_id: uid };
			const { user_id: _u, ...pub } = t;
			emit(uid, 'task_update', pub, threadId);
			return t;
		}
	});
	const call = async (method: string, path: string, body: Record<string, unknown> = {}) => {
		for (const r of routes) {
			const m = path.match(r.re);
			if (r.method === method && m) {
				const res = await r.h({ uid: 'u1', body, m, q: new URLSearchParams() });
				const text = await res.text();
				return { status: res.status, body: text ? JSON.parse(text) : undefined };
			}
		}
		throw new Error(`no route ${method} ${path}`);
	};

	it('runs 12 agents with an approval, a failure, a retry and a merged answer', async () => {
		emitted = [];
		const t = { ...task({ id: 'seo1', status: 'running' }), user_id: 'u1' };
		live.apply(E('task_update', task({ id: 'seo1' })));
		const gate: TaskGate = { stopped: false, wake: null, decision: null };
		// fast clock: every wait is a macrotask, so the run finishes in a few seconds of real time
		const ctx = { ...base, wait: () => new Promise<boolean>((r) => setTimeout(() => r(!gate.stopped), 0)), gate };
		const done = runAgentsDemo(ctx, 'u1', t, 't1');
		const until = async (f: () => boolean, ms = 8000) => {
			const end = Date.now() + ms;
			while (!f()) {
				if (Date.now() > end) throw new Error('timeout');
				await new Promise((r) => setTimeout(r, 5));
			}
		};
		await until(() => agents.list('seo1').length === SEO_AGENTS.length);
		expect(SEO_AGENTS.length).toBe(12);
		// the crawl agent asks before submitting the sitemap
		await until(() => agents.needsUser('seo1').length === 1);
		const crawl = agents.needsUser('seo1')[0]!;
		expect(crawl.name).toBe('Crawl & site map');
		expect(agents.approvalFor('seo1', crawl.id)?.summary).toBe('Submit sitemap to Search Console?');
		expect(live.tasks.seo1?.status).toBe('waiting');
		// a message to a running agent is queued and logged
		const other = agents.list('seo1').find((a) => a.status === 'running')!;
		expect((await call('POST', `/api/tasks/seo1/agents/${other.id}/message`, { text: 'focus on /blog' })).body).toEqual({ status: 'queued' });
		expect(agents.log('seo1', other.id).some((l) => l.role === 'user' && l.text === 'focus on /blog')).toBe(true);
		expect((await call('POST', `/api/tasks/seo1/agents/${crawl.id}/retry`, {})).body.error.code).toBe('agent_running');
		gate.decision = 'approve';
		gate.wake?.();
		// the backlink agent fails once (timeout) and can be retried
		await until(() => agents.list('seo1').some((a) => a.name === 'Backlink audit' && a.status === 'failed'));
		const failed = agents.list('seo1').find((a) => a.name === 'Backlink audit')!;
		expect(failed.error).toMatch(/Timed out/);
		expect(failed.can).toEqual(['retry']);
		const r = await call('POST', `/api/tasks/seo1/agents/${failed.id}/retry`, {});
		expect(r.status).toBe(202);
		expect(r.body.agent).toMatchObject({ retry_of: failed.id, attempt: 2, name: 'Backlink audit' });
		await done;
		const list = agents.list('seo1');
		expect(list).toHaveLength(13);
		expect(list.filter((a) => a.status === 'done')).toHaveLength(12);
		// steps keep the arguments in detail and the output preview in result
		const crawlSteps = agents.get('seo1', crawl.id)!.steps;
		expect(crawlSteps[0]).toMatchObject({ detail: 'GET https://abc.com/robots.txt', result: '200 (14 lines, sitemap not listed)', state: 'done' });
		// written files were uploaded: they carry file_id (from the file events with agent_id)
		const audit = list.flatMap((a) => a.files).find((f) => f.path === 'seo/audit.md');
		expect(audit?.file_id).toMatch(/^fil_/);
		expect(emitted.some((e) => e.kind === 'file' && (e.payload as { agent_id?: string }).agent_id)).toBe(true);
		expect(agents.get('seo1', crawl.id)?.summary).toMatch(/Submitted to Search Console/);
		const files = list.flatMap((a) => a.files.map((f) => f.path));
		expect(files).toEqual(expect.arrayContaining(['seo/keywords.csv', 'seo/audit.md']));
		expect(agents.summary('seo1').tokens_in).toBeGreaterThan(0);
		expect(live.tasks.seo1?.status).toBe('done');
		const final = live.messages.t1?.find((m) => m.task_id === 'seo1' && m.role === 'assistant');
		expect(final?.content).toMatch(/SEO plan for abc\.com\. 12 of 12 agents finished/);
		// the task is over: no more controls
		expect(list.every((a) => a.can.length === 0)).toBe(true);
		expect((await call('POST', `/api/tasks/seo1/agents/${failed.id}/retry`, {})).body.error.code).toBe('task_finished');
		const calls = (window as unknown as { __synusMockAgents: { action: string }[] }).__synusMockAgents;
		expect(calls.map((c) => c.action)).toEqual(expect.arrayContaining(['message', 'retry']));
		// both the new events and the legacy subagent_delta were sent
		expect(emitted.some((e) => e.kind === 'subagent_delta')).toBe(true);
	}, 20000);

	it('pause, resume and stop work on a live agent; stopping the task stops them all', async () => {
		const t = { ...task({ id: 'seo2' }), user_id: 'u1' };
		live.apply(E('task_update', task({ id: 'seo2' })));
		const gate: TaskGate = { stopped: false, wake: null, decision: null };
		const ctx = { ...base, wait: () => new Promise<boolean>((r) => setTimeout(() => r(!gate.stopped), 0)), gate };
		const done = runAgentsDemo(ctx, 'u1', t, 't1');
		const until = async (f: () => boolean, ms = 8000) => {
			const end = Date.now() + ms;
			while (!f()) {
				if (Date.now() > end) throw new Error('timeout');
				await new Promise((r) => setTimeout(r, 5));
			}
		};
		await until(() => agents.list('seo2').some((a) => a.status === 'running' && a.name === 'Keyword research'));
		const kw = agents.list('seo2').find((a) => a.name === 'Keyword research')!;
		expect((await call('POST', `/api/tasks/seo2/agents/${kw.id}/pause`)).status).toBe(202);
		await until(() => agents.get('seo2', kw.id)?.status === 'paused');
		expect(agents.get('seo2', kw.id)?.can).toEqual(['resume', 'stop', 'message']);
		expect((await call('POST', `/api/tasks/seo2/agents/${kw.id}/resume`)).status).toBe(202);
		await until(() => agents.get('seo2', kw.id)?.status === 'running');
		expect((await call('POST', `/api/tasks/seo2/agents/${kw.id}/stop`)).status).toBe(202);
		await until(() => agents.get('seo2', kw.id)?.status === 'stopped');
		expect((await call('POST', `/api/tasks/seo2/agents/${kw.id}/pause`)).body.error.code).toBe('agent_finished');
		expect((await call('POST', '/api/tasks/seo2/agents/nope/pause')).body.error.code).toBe('agent_not_found');
		expect((await call('GET', '/api/tasks/seo2/agents')).body).toMatchObject({ supported: true, all_paused: false });
		expect((await call('POST', '/api/tasks/seo2/agents/pause-all')).status).toBe(202);
		expect((await call('GET', '/api/tasks/seo2/agents')).body.all_paused).toBe(true);
		// Stop on the whole task
		gate.stopped = true;
		gate.wake?.();
		await done;
		expect(live.tasks.seo2?.status).toBe('stopped');
		expect(agents.list('seo2').every((a) => ['done', 'failed', 'stopped'].includes(a.status))).toBe(true);
	}, 20000);

	it('Bypass auto-approves helpers; a finished helper can be followed up after the task ended', async () => {
		const t = { ...task({ id: 'seo3' }), user_id: 'u1' };
		live.apply(E('task_update', task({ id: 'seo3' })));
		const gate: TaskGate = { stopped: false, wake: null, decision: null };
		const ctx = { ...base, bypass: () => true, wait: () => new Promise<boolean>((r) => setTimeout(() => r(!gate.stopped), 0)), gate };
		const until = async (f: () => boolean, ms = 8000) => {
			const end = Date.now() + ms;
			while (!f()) {
				if (Date.now() > end) throw new Error('timeout');
				await new Promise((r) => setTimeout(r, 5));
			}
		};
		await runAgentsDemo(ctx, 'u1', t, 't1');
		expect(live.tasks.seo3?.status).toBe('done');
		const crawl = agents.list('seo3').find((a) => a.name === 'Crawl & site map')!;
		// no approval card: the step says it was allowed automatically
		expect(crawl.steps.some((s) => s.tool === 'approval' && /automatically/.test(s.title))).toBe(true);
		expect(live.pendingApprovals('seo3')).toHaveLength(0);
		expect(agents.canFollowup('seo3', crawl.id)).toBe(true);
		// the state posts to the mock route; the new task streams a short answer
		const spy = vi.spyOn(api, 'followupAgent').mockImplementation(async (taskId, agentId, b) => {
			const r = await call('POST', `/api/tasks/${taskId}/agents/${agentId}/followup`, b as unknown as Record<string, unknown>);
			if (r.status !== 202) throw new ApiError(r.status, r.body.error.code, r.body.error.message);
			return r.body;
		});
		const newTask = await agents.followup('seo3', crawl.id, 'Add the blog to the sitemap too');
		expect(newTask).toMatch(/^fu/);
		const sent = spy.mock.calls[0]![2];
		expect(sent).toMatchObject({ text: 'Add the blog to the sitemap too', name: 'Crawl & site map', goal: crawl.goal });
		expect(sent.files).toEqual(expect.arrayContaining(['seo/sitemap.xml']));
		expect(agents.followupTasks('seo3', crawl.id)).toEqual([newTask]);
		await until(() => live.tasks[newTask!]?.status === 'done', 10000);
		const conv = agents.conversation('seo3', crawl.id);
		const userAt = conv.findIndex((l) => l.role === 'user' && l.text === 'Add the blog to the sitemap too');
		expect(userAt).toBeGreaterThanOrEqual(0);
		expect(conv.slice(userAt + 1).some((l) => l.role === 'agent' && /picking up where I left off/.test(l.text))).toBe(true);
		// a running helper (unknown here) or a bad text is refused
		expect((await call('POST', `/api/tasks/seo3/agents/${crawl.id}/followup`, { text: ' ' })).body.error.code).toBe('invalid_text');
		expect((await call('POST', '/api/tasks/nope/agents/x/followup', { text: 'hi' })).status).toBe(404);
	}, 20000);
});

describe('agents v2: step result, helper files, follow-up', () => {
	it('agent_step keeps detail and result; a file event with agent_id sets file_id on the matching path', () => {
		live.apply(spawned({ id: 'a1' }));
		live.apply(E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: 's1', title: 'Write', state: 'running', tool: 'write_file', detail: 'seo/audit.md', started_at: 1, elapsed_ms: 0 } }));
		live.apply(E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: 's1', title: 'Write', state: 'done', result: 'Wrote 2 KB', started_at: 1, elapsed_ms: 5 } }));
		expect(agents.get('k1', 'a1')?.steps[0]).toMatchObject({ detail: 'seo/audit.md', result: 'Wrote 2 KB', state: 'done' });
		live.apply(E('agent_updated', { task_id: 'k1', agent_id: 'a1', patch: { files: [{ path: 'seo/audit.md', action: 'written' }] } }));
		live.apply(E('file', { task_id: 'k1', agent_id: 'a1', file: { id: 'f9', name: 'audit.md', mime: 'text/markdown', size: 3, created_at: 1 } }));
		expect(agents.get('k1', 'a1')?.files).toEqual([{ path: 'seo/audit.md', action: 'written', file_id: 'f9' }]);
		// the chat's file list has it too
		expect(live.files.k1?.map((f) => f.id)).toEqual(['f9']);
	});

	it('followup sends the helper context, logs the note and keeps the log after the task ended', async () => {
		live.apply(spawned({ id: 'a1', name: 'Crawler' }));
		live.apply(E('agent_message', { task_id: 'k1', agent_id: 'a1', line: { role: 'agent', text: 'Found 3 broken links.\n', at: 2 } }));
		live.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'done', summary: 'All good.', ended_at: 9, tokens_in: 1, tokens_out: 1, files: [{ path: 'a.csv', action: 'written' }, { path: 'b.csv', action: 'read' }] }));
		live.apply(E('task_update', task({ status: 'done', finished_at: 10 })));
		expect(agents.log('k1', 'a1').map((l) => l.text)).toEqual(['Found 3 broken links.\n']);
		const fu = vi.spyOn(api, 'followupAgent').mockResolvedValue({ task_id: 'k2' });
		expect(await agents.followup('k1', 'a1', '  and the images?  ')).toBe('k2');
		expect(fu).toHaveBeenCalledWith('k1', 'a1', { text: 'and the images?', name: 'Crawler', goal: 'Crawl', summary: 'All good.', files: ['a.csv'] });
		expect(agents.log('k1', 'a1').at(-1)).toMatchObject({ role: 'user', text: 'and the images?' });
		// the reply of the new task joins the conversation
		live.apply(E('message', { id: 'm1', thread_id: 't1', role: 'assistant', content: 'Images checked.', task_id: 'k2', created_at: Date.now() + 1000 }));
		expect(agents.conversation('k1', 'a1').at(-1)).toMatchObject({ role: 'agent', text: 'Images checked.' });
	});

	it('followup on a running helper sends a plain message; empty text is refused', async () => {
		live.apply(spawned({ id: 'a1' }));
		const msg = vi.spyOn(api, 'messageAgent').mockResolvedValue({ status: 'queued' });
		const fu = vi.spyOn(api, 'followupAgent');
		expect(await agents.followup('k1', 'a1', 'hi')).toBe('k1');
		expect(msg).toHaveBeenCalledWith('k1', 'a1', 'hi');
		expect(fu).not.toHaveBeenCalled();
		live.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'done', summary: '', ended_at: 9, tokens_in: 0, tokens_out: 0, files: [] }));
		const push = vi.spyOn(toast, 'push');
		expect(await agents.followup('k1', 'a1', '   ')).toBeNull();
		expect(push).toHaveBeenCalledWith('warn', 'Write a message first.');
		expect(fu).not.toHaveBeenCalled();
	});
});

describe('helper names across the cycles of one chat', () => {
	it('numbers default names sequentially over tasks, oldest task first', () => {
		live.apply(E('task_update', task({ id: 'k2', started_at: 100 })));
		const sp = (taskId: string, id: string, name: string, started_at: number) =>
			E('agent_spawned', { task_id: taskId, agent: agent({ id, task_id: taskId, name, started_at }) });
		// cycle 2 arrives first in the stream; cycle 1 has 3 helpers, cycle 2 has 2 (each from "Agent 1")
		live.apply(sp('k2', 'b1', 'Agent 1', 101));
		live.apply(sp('k2', 'b2', 'Agent 2', 102));
		live.apply(sp('k1', 'a1', 'Agent 1', 5));
		live.apply(sp('k1', 'a2', 'Agent 2', 6));
		live.apply(sp('k1', 'a3', 'Agent 3', 7));
		const names = ['k1', 'k2'].flatMap((t) => agents.list(t).map((a) => a.name));
		expect(names).toEqual(['Agent 1', 'Agent 2', 'Agent 3', 'Agent 4', 'Agent 5']);
		expect(new Set(names).size).toBe(5);
	});

	it('keeps custom names and does not touch other chats', () => {
		live.apply(E('task_update', task({ id: 'k2', started_at: 100 })));
		live.apply(E('task_update', task({ id: 'x1', thread_id: 't2', started_at: 50 }), 't2'));
		live.apply(E('agent_spawned', { task_id: 'k1', agent: agent({ id: 'a1', name: 'Agent 1' }) }));
		live.apply(E('agent_spawned', { task_id: 'k2', agent: agent({ id: 'b1', task_id: 'k2', name: 'Researcher' }) }));
		live.apply(E('agent_spawned', { task_id: 'k2', agent: agent({ id: 'b2', task_id: 'k2', name: 'Agent 2' }) }));
		live.apply(E('agent_spawned', { task_id: 'x1', agent: agent({ id: 'c1', task_id: 'x1', name: 'Agent 1' }) }, 't2'));
		expect(agents.list('k2').map((a) => a.name)).toEqual(['Researcher', 'Agent 2']);
		expect(agents.list('x1').map((a) => a.name)).toEqual(['Agent 1']);
	});
});
