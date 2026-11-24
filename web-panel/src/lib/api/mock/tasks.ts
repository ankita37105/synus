// Mock task routes: list, stop, and respond to an approval / clarify card. The runs themselves are
// in ./run.ts and ./cloudRun.ts; they wait on the Ctx in ctxs (./state.ts) that these routes wake.
import { S, json, fail, strip, mine, ctxs } from './state';
import { route } from './router';

/** every body POSTed to /api/tasks/{id}/respond, for tests to check the wire shape */
export const respondLog: Record<string, unknown>[] = [];

/** GET /api/tasks, POST /api/tasks/{id}/stop, POST /api/tasks/{id}/respond */
export function registerTaskRoutes() {
	route('GET', '/api/tasks', true, ({ uid, q }) => {
		const st = q.get('status');
		return json(200, { tasks: mine(S.tasks, uid).filter((t) => !st || t.status === st).map(strip) });
	});
	route('POST', '/api/tasks/([^/]+)/stop', true, ({ m }) => {
		const c = ctxs.get(m[1] as string);
		if (c) {
			c.stopped = true;
			c.wake?.();
		}
		return json(202);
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
