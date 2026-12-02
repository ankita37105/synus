// Mock task routes: list, stop, and respond to an approval / clarify card. The runs themselves are
// in ./run.ts and ./cloudRun.ts; they wait on the Ctx in ctxs (./state.ts) that these routes wake.
import { S, json, fail, strip, mine, ctxs, emit } from './state';
import { route } from './router';

/** every body POSTed to /api/tasks/{id}/respond, for tests to check the wire shape */
export const respondLog: Record<string, unknown>[] = [];

/** per user: helper tasks cleared from the sidebar agents tree (POST .../dismiss); GET /api/tasks leaves them out */
export const dismissedTasks = new Map<string, Set<string>>();
const dismissedOf = (uid: string) => dismissedTasks.get(uid) ?? dismissedTasks.set(uid, new Set()).get(uid)!;
const FINISHED = ['done', 'failed', 'stopped'];

/** GET /api/tasks, POST /api/tasks/{id}/stop, POST /api/tasks/{id}/respond, POST /api/tasks/{id}/dismiss, POST /api/threads/{id}/helpers/dismiss */
export function registerTaskRoutes() {
	route('GET', '/api/tasks', true, ({ uid, q }) => {
		const st = q.get('status');
		const gone = dismissedOf(uid);
		const all = q.get('include_dismissed');
		return json(200, { tasks: mine(S.tasks, uid).filter((t) => (!st || t.status === st) && (all || !gone.has(t.id))).map(strip) });
	});
	route('POST', '/api/tasks/([^/]+)/stop', true, ({ m }) => {
		const c = ctxs.get(m[1] as string);
		if (c) {
			c.stopped = true;
			c.wake?.();
		}
		return json(202);
	});
	route('POST', '/api/tasks/([^/]+)/dismiss', true, ({ uid, m }) => {
		const t = mine(S.tasks, uid).find((x) => x.id === m[1]);
		if (!t) return fail(404, 'task_not_found', 'No such task.');
		if (!FINISHED.includes(t.status)) return fail(409, 'task_active', 'The task is still working.');
		dismissedOf(uid).add(t.id);
		emit(uid, 'task_dismissed', { thread_id: t.thread_id, task_ids: [t.id] }, t.thread_id);
		return json(200, { dismissed: 1, task_ids: [t.id] });
	});
	route('POST', '/api/threads/([^/]+)/helpers/dismiss', true, ({ uid, m, q }) => {
		const status = q.get('status');
		const ok = (s: string) => (status === 'failed' ? s === 'failed' || s === 'stopped' : status === 'done' ? s === 'done' : FINISHED.includes(s));
		if (status !== 'failed' && status !== 'done' && status !== 'all') return fail(400, 'invalid_status', 'status must be failed, done or all');
		if (!S.threads.some((t) => t.id === m[1] && t.user_id === uid)) return fail(404, 'thread_not_found', 'No such chat.');
		const gone = dismissedOf(uid);
		const ids = mine(S.tasks, uid).filter((t) => t.thread_id === m[1] && !!t.parent_task_id && !gone.has(t.id) && ok(t.status)).map((t) => t.id);
		for (const id of ids) gone.add(id);
		if (ids.length) emit(uid, 'task_dismissed', { thread_id: m[1], task_ids: ids }, m[1]);
		return json(200, { dismissed: ids.length, task_ids: ids });
	});
	route('POST', '/api/tasks/([^/]+)/respond', true, ({ body, m }) => {
		const c = ctxs.get(m[1] as string);
		if (!c) return fail(409, 'not_waiting', 'This task is no longer waiting for you.');
		respondLog.push({ task_id: m[1], ...body });
		if (c.pendingId && body.approval_id !== c.pendingId) return fail(409, 'not_waiting', 'That approval is no longer waiting for you.');
		if (body.decision === 'answer') {
			if (!String(body.text ?? '').trim()) return fail(400, 'invalid_request', 'Write an answer first.');
			c.answer = String(body.text);
			c.decision = 'approve';
		} else {
			if (body.decision !== 'approve' && body.decision !== 'deny') return fail(400, 'invalid_request', 'decision must be approve, deny or answer.');
			const choice = String(body.choice ?? (body.decision === 'deny' ? 'deny' : 'once'));
			if (c.privileged && (choice === 'session' || choice === 'always')) return fail(400, 'invalid_choice', 'A system change can only be approved once.');
			c.choice = choice;
			c.decision = body.decision === 'approve' ? 'approve' : 'deny';
		}
		c.wake?.();
		return json(202);
	});
}
