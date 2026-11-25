// Mock account: signed-in sessions (devices), password change, account delete, and the active
// announcements every user sees.
import { S, save, json, fail } from './state';
import { route } from './router';
import { clearCookie, hashPassword, verifyPassword } from './auth';

const iso = (t: number) => new Date(t).toISOString();

/** GET /api/sessions, DELETE /api/sessions/{id}, POST /api/account/password, DELETE /api/account, GET /api/announcements */
export function registerAccountRoutes() {
	route('GET', '/api/sessions', true, ({ uid, sid }) =>
		json(200, {
			sessions: S.sessions
				.filter((x) => x.user_id === uid)
				.sort((x, y) => y.last_seen_at - x.last_seen_at)
				.map((x) => ({
					id: x.id,
					created_at: iso(x.created_at),
					last_seen_at: iso(x.last_seen_at),
					user_agent: x.user_agent,
					current: x.id === sid
				}))
		})
	);
	route('DELETE', '/api/sessions/([^/]+)', true, ({ uid, sid, m }) => {
		const x = S.sessions.find((y) => y.id === m[1] && y.user_id === uid);
		if (!x) return fail(404, 'not_found', 'Session not found.');
		S.sessions = S.sessions.filter((y) => y !== x);
		if (x.id === sid) clearCookie();
		save();
		return json(204);
	});
	route('POST', '/api/account/password', true, async ({ uid, sid, body }) => {
		const u = S.users.find((x) => x.id === uid);
		if (!u) return fail(401, 'unauthorized', 'Please log in.');
		if (!(await verifyPassword(String(body.current_password ?? ''), u.password_hash)))
			return fail(403, 'invalid_password', 'Your current password is incorrect.');
		const next = String(body.new_password ?? '');
		if (next.length < 8 || next.length > 72) return fail(400, 'weak_password', 'New password must be at least 8 characters.');
		u.password_hash = await hashPassword(next);
		const before = S.sessions.length;
		S.sessions = S.sessions.filter((x) => x.user_id !== uid || x.id === sid);
		save();
		return json(200, { revoked_sessions: before - S.sessions.length });
	});
	route('DELETE', '/api/account', true, async ({ uid, body }) => {
		const u = S.users.find((x) => x.id === uid);
		if (!u) return fail(401, 'unauthorized', 'Please log in.');
		if (!(await verifyPassword(String(body.password ?? ''), u.password_hash)))
			return fail(403, 'invalid_password', 'That password is incorrect.');
		S.users = S.users.filter((x) => x.id !== uid);
		S.sessions = S.sessions.filter((x) => x.user_id !== uid);
		S.nodes = S.nodes.filter((x) => x.user_id !== uid);
		S.secrets = S.secrets.filter((x) => x.user_id !== uid);
		const tids = new Set(S.threads.filter((x) => x.user_id === uid).map((x) => x.id));
		S.threads = S.threads.filter((x) => x.user_id !== uid);
		S.projects = S.projects.filter((x) => x.user_id !== uid);
		S.messages = S.messages.filter((x) => !tids.has(x.thread_id));
		S.tasks = S.tasks.filter((x) => x.user_id !== uid);
		S.files = S.files.filter((x) => x.user_id !== uid);
		S.schedules = S.schedules.filter((x) => x.user_id !== uid);
		delete S.rules[uid];
		delete S.agents[uid];
		S.bots = S.bots.filter((x) => x.user_id !== uid);
		S.botFolders = S.botFolders.filter((x) => x.user_id !== uid);
		clearCookie();
		save();
		return json(204);
	});
	route('GET', '/api/announcements', true, () => json(200, { announcements: S.announcements.filter((x) => x.active) }));
}
