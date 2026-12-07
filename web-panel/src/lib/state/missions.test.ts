import { describe, it, expect, beforeEach, vi } from 'vitest';
import { missions, threadSettings, normMission } from '$lib/state/missions.svelte';
import { unread } from '$lib/state/unread.svelte';
import { live } from '$lib/state/live.svelte';
import { toast } from '$lib/state/toast.svelte';
import { api, ApiError } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';
import type { DigestNeed, FileInfo, Message, Mission, Task, Thread } from '$lib/api/types';
import { registerMissionsMock, type MissionsMockStore } from '$lib/api/mock/missions';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown, threadId = 't1'): StoredEvent => ({ seqId: ++seq, threadId, kind, payload, createdAt: 1000 + seq });
const mission = (over: Partial<Mission> = {}): Mission => ({
	thread_id: 't1',
	goal: 'Grow the newsletter',
	state: 'active',
	cycle: 1,
	cycles_today: 1,
	daily_cap: 200,
	next_wake_at: 5000,
	idle: 0,
	last_report: 'Cycle 1: done.',
	needs: [],
	updated_at: 100,
	...over
});
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'n1', title: 'x', status: 'running', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, ...over
});

beforeEach(() => {
	live.reset();
	live.hooks = {};
	seq = 0;
});

describe('missions state', () => {
	it('normMission fills defaults and rejects junk', () => {
		expect(normMission(null, 't1')).toBeNull();
		expect(normMission({ goal: 'g', state: 'weird' }, 't9')).toMatchObject({ thread_id: 't9', goal: 'g', state: 'paused', daily_cap: 200, needs: [] });
	});

	it('load and mission_updated events fill byThread; an older event never overwrites a newer one', async () => {
		vi.spyOn(api, 'mission').mockResolvedValue(mission());
		expect(await missions.load('t1')).toMatchObject({ state: 'active', cycle: 1 });
		live.apply(E('mission_updated', { thread_id: 't1', mission: mission({ cycle: 2, updated_at: 200, last_report: 'Cycle 2' }) }));
		expect(missions.get('t1')?.cycle).toBe(2);
		live.apply(E('mission_updated', { thread_id: 't1', mission: mission({ cycle: 1, updated_at: 150 }) }));
		expect(missions.get('t1')?.cycle).toBe(2);
		expect(missions.isOn('t1')).toBe(true);
		live.apply(E('mission_updated', { thread_id: 't1', mission: mission({ state: 'blocked', needs: ['Connect Gmail'], updated_at: 300 }) }));
		expect(missions.get('t1')).toMatchObject({ state: 'blocked', needs: ['Connect Gmail'] });
		live.apply(E('mission_updated', { thread_id: 't1', mission: null }));
		expect(missions.get('t1')).toBeNull();
	});

	it('an older hub without missions reads as none', async () => {
		vi.spyOn(api, 'mission').mockRejectedValue(new ApiError(404, 'not_found', 'no'));
		expect(await missions.load('t2')).toBeNull();
		expect('t2' in missions.byThread).toBe(true);
	});

	it('set validates, calls the API and takes the reply; errors toast', async () => {
		const push = vi.spyOn(toast, 'push');
		const put = vi.spyOn(api, 'setMission').mockResolvedValue(mission({ state: 'paused', next_wake_at: 0, updated_at: 50 }));
		expect(await missions.resume('t3')).toBeNull();
		expect(push).toHaveBeenCalledWith('warn', 'Say what your bot should keep working on.');
		expect(put).not.toHaveBeenCalled();
		expect(await missions.start('t1', '  Grow it  ')).toMatchObject({ state: 'paused' });
		expect(put).toHaveBeenCalledWith('t1', { goal: 'Grow it', state: 'active' });
		const err = vi.spyOn(toast, 'err');
		put.mockRejectedValue(new ApiError(500, 'x', 'boom'));
		expect(await missions.pause('t1')).toBeNull();
		expect(err).toHaveBeenCalled();
		expect(missions.busy.t1).toBeUndefined();
	});
});

describe('thread settings (Bypass)', () => {
	it('setBypass is optimistic and rolls back when the hub refuses', async () => {
		vi.spyOn(api, 'threadSettings').mockResolvedValue({ bypass: false });
		expect(await threadSettings.load('t1')).toBe(false);
		const put = vi.spyOn(api, 'setThreadSettings').mockResolvedValue({ bypass: true });
		expect(await threadSettings.setBypass('t1', true)).toBe(true);
		expect(put).toHaveBeenCalledWith('t1', { bypass: true });
		expect(threadSettings.isBypass('t1')).toBe(true);
		vi.spyOn(toast, 'err').mockImplementation(() => 0);
		put.mockRejectedValue(new ApiError(500, 'x', 'no'));
		expect(await threadSettings.setBypass('t1', false)).toBe(false);
		expect(threadSettings.isBypass('t1')).toBe(true);
	});
});

describe('unread', () => {
	it('counts tasks that end while live (not replays), skips the open chat, marks read with the newest seq', async () => {
		live.apply(E('task_update', task({ id: 'a' }), 't1'));
		live.apply(E('task_update', task({ id: 'a', status: 'done' }), 't1'));
		expect(unread.count('t1')).toBe(0); // replay: status not open
		live.status = 'open';
		live.apply(E('task_update', task({ id: 'b' }), 't1'));
		live.apply(E('task_update', task({ id: 'b', status: 'done' }), 't1'));
		live.apply(E('task_update', task({ id: 'b', status: 'done' }), 't1')); // repeat: no double count
		expect(unread.count('t1')).toBe(1);
		expect(unread.total).toBe(1);
		const seen = vi.spyOn(api, 'markSeen').mockResolvedValue(undefined);
		unread.open('t1');
		await Promise.resolve();
		expect(unread.count('t1')).toBe(0);
		expect(seen).toHaveBeenCalledWith('t1', unread.seqOf('t1'));
		expect(unread.seqOf('t1')).toBe(seq);
		// the open chat never counts
		live.apply(E('task_update', task({ id: 'c', thread_id: 't1' }), 't1'));
		live.apply(E('task_update', task({ id: 'c', thread_id: 't1', status: 'failed' }), 't1'));
		expect(unread.count('t1')).toBe(0);
		vi.spyOn(api, 'unread').mockResolvedValue({ t1: 3, t2: 2 });
		await unread.load();
		expect(unread.counts).toEqual({ t2: 2 });
	});
});

describe('missions mock', () => {
	type H = (a: { uid: string; body: Record<string, unknown>; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
	const routes: { method: string; re: RegExp; h: H }[] = [];
	const json = (status: number, body?: unknown) => new Response(body === undefined ? null : JSON.stringify(body), { status });
	const fail = (status: number, code: string, message: string) => json(status, { error: { code, message } });
	const store: MissionsMockStore = { missions: {}, threadSettings: {}, seen: {}, finishSeq: {} };
	const threads: (Thread & { user_id: string })[] = [{ id: 't1', user_id: 'u1', title: 'Chat', created_at: 1, updated_at: 1 }];
	const tasks: (Task & { user_id: string })[] = [];
	const messages: (Message & { user_id: string })[] = [];
	const files: (FileInfo & { user_id: string })[] = [];
	const pending: DigestNeed[] = [];
	let mseq = 0;
	const events: { kind: string; payload: any }[] = [];
	const mock = registerMissionsMock({
		route: (method, path, h) => routes.push({ method, re: new RegExp(`^${path}$`), h: h as H }),
		json,
		fail,
		emit: (_u, kind, payload) => {
			mseq++;
			const p = payload as Partial<Task>;
			if (kind === 'task_update' && p.id && ['done', 'failed', 'stopped'].includes(String(p.status)) && !store.finishSeq[p.id]) store.finishSeq[p.id] = mseq;
			events.push({ kind, payload: JSON.parse(JSON.stringify(payload)) });
		},
		save: () => {},
		store: () => store,
		threads: () => threads,
		tasks: () => tasks,
		messages: () => messages,
		files: () => files,
		pending: () => pending
	});
	const call = async (method: string, path: string, body: Record<string, unknown> = {}) => {
		const url = new URL(path, 'http://x');
		for (const r of routes) {
			const m = url.pathname.match(r.re);
			if (r.method === method && m) {
				const res = await r.h({ uid: 'u1', body, m, q: url.searchParams });
				const text = await res.text();
				return { status: res.status, body: text ? JSON.parse(text) : undefined };
			}
		}
		throw new Error(`no route ${method} ${path}`);
	};
	const until = async (f: () => boolean, ms = 8000) => {
		const end = Date.now() + ms;
		while (!f()) {
			if (Date.now() > end) throw new Error('timeout');
			await new Promise((r) => setTimeout(r, 20));
		}
	};

	it('mission, settings, seen, digest and unread routes', async () => {
		expect((await call('GET', '/api/threads/t1/mission')).body).toEqual({ mission: null });
		expect((await call('PUT', '/api/threads/t1/mission', { state: 'active' })).body.error.code).toBe('invalid_goal');
		expect((await call('PUT', '/api/threads/t1/mission', { state: 'nope', goal: 'x' })).body.error.code).toBe('invalid_state');
		expect((await call('GET', '/api/threads/zz/mission')).status).toBe(404);

		// a mission about email: cycle 1 reports, cycle 2 blocks on Gmail
		const r = await call('PUT', '/api/threads/t1/mission', { state: 'active', goal: 'Answer my email every morning' });
		expect(r.body.mission).toMatchObject({ thread_id: 't1', state: 'active', cycle: 0, goal: 'Answer my email every morning' });
		expect(r.body.mission.next_wake_at).toBeLessThanOrEqual(Date.now());
		expect(events.at(-1)).toMatchObject({ kind: 'mission_updated', payload: { thread_id: 't1' } });

		mock.cycleNow('u1', 't1');
		await until(() => store.missions['u1/t1']!.cycle === 1 && tasks.every((t) => t.status === 'done') && events.at(-1)?.kind === 'mission_updated');
		const m1 = store.missions['u1/t1']!;
		expect(m1.last_report).toMatch(/^Cycle 1:/);
		expect(m1.next_wake_at).toBeGreaterThan(Date.now());
		expect(tasks[0]).toMatchObject({ title: 'Mission · cycle 1', status: 'done' });
		expect(messages[0]?.content).toBe(m1.last_report);

		// unread and digest see the finished cycle
		expect((await call('GET', '/api/unread')).body).toEqual({ threads: { t1: 1 } });
		const d = await call('GET', '/api/threads/t1/digest?since=0');
		expect(d.body.items).toHaveLength(1);
		expect(d.body.items[0]).toMatchObject({ title: 'Mission · cycle 1', status: 'done', summary: m1.last_report, files: [] });
		expect(d.body.mission.cycle).toBe(1);
		expect((await call('PUT', '/api/threads/t1/seen', { seq: mseq })).status).toBe(204);
		expect((await call('PUT', '/api/threads/t1/seen', { seq: 1 })).status).toBe(204);
		expect(store.seen['u1/t1']).toBe(mseq); // only moves forward
		expect((await call('GET', '/api/unread')).body).toEqual({ threads: {} });
		expect((await call('GET', `/api/threads/t1/digest?since=${mseq}`)).body.items).toHaveLength(0);

		mock.cycleNow('u1', 't1');
		await until(() => store.missions['u1/t1']!.state === 'blocked');
		expect(store.missions['u1/t1']).toMatchObject({ cycle: 2, needs: ['Connect Gmail'], next_wake_at: 0 });
		const d2 = await call('GET', '/api/threads/t1/digest?since=0');
		expect(d2.body.needs_you).toEqual([expect.objectContaining({ kind: 'mission_blocked' })]);

		// pause
		expect((await call('PUT', '/api/threads/t1/mission', { state: 'paused' })).body.mission).toMatchObject({ state: 'paused', next_wake_at: 0 });

		// Bypass per chat
		expect((await call('GET', '/api/threads/t1/settings')).body).toEqual({ settings: { bypass: false } });
		expect((await call('PUT', '/api/threads/t1/settings', { bypass: 'yes' })).status).toBe(400);
		expect((await call('PUT', '/api/threads/t1/settings', { bypass: true })).body).toEqual({ settings: { bypass: true } });
		expect(mock.bypass('u1', 't1')).toBe(true);
		expect((await call('GET', '/api/threads/t1/settings')).body.settings.bypass).toBe(true);

		// keep_working on a message starts (or keeps) the mission with the message as the goal
		expect(mock.keep('u1', 't1', 'Post one tweet a day')).toMatchObject({ state: 'active', goal: 'Post one tweet a day', needs: [] });
	}, 20000);
});

describe('missions.shown', () => {
	it('hides a finished mission 10 minutes after it ended, keeps other states', async () => {
		const { missions } = await import('./missions.svelte');
		const now = 1_800_000_000_000;
		const base = { thread_id: 't-shown', goal: 'g', cycle: 1, cycles_today: 0, daily_cap: 0, next_wake_at: 0, idle: 0, last_report: '', needs: [], plan: [] };
		missions.byThread['t-shown'] = { ...base, state: 'done', updated_at: now - 11 * 60_000 } as never;
		expect(missions.shown('t-shown', now)).toBeNull();
		missions.byThread['t-shown'] = { ...base, state: 'done', updated_at: now - 60_000 } as never;
		expect(missions.shown('t-shown', now)).not.toBeNull();
		missions.byThread['t-shown'] = { ...base, state: 'paused', updated_at: now - 99 * 60_000 } as never;
		expect(missions.shown('t-shown', now)).not.toBeNull();
	});
});
