// Mock schedules (seeded when a user's first server comes online, see ./servers.ts) and the
// user's approval rules (seeded at register, see ./auth.ts).
import { S, save, json, fail, strip, mine } from './state';
import { route } from './router';

/** GET /api/schedules, POST /api/schedules/{id}/(enable|disable), GET/PUT /api/rules */
export function registerScheduleRoutes() {
	route('GET', '/api/schedules', true, ({ uid }) => json(200, { schedules: mine(S.schedules, uid).map(strip) }));
	route('POST', '/api/schedules/([^/]+)/(enable|disable)', true, ({ uid, m }) => {
		const s = S.schedules.find((x) => x.id === m[1] && x.user_id === uid);
		if (!s) return fail(404, 'not_found', 'Schedule not found.');
		s.enabled = m[2] === 'enable';
		s.next_run = s.enabled ? Date.now() + 3 * 3600_000 : null;
		save();
		return json(202);
	});
	route('GET', '/api/rules', true, ({ uid }) => json(200, { rules: S.rules[uid] ?? [] }));
	route('PUT', '/api/rules', true, ({ uid, body }) => {
		S.rules[uid] = body.rules ?? [];
		save();
		return json(200, { rules: S.rules[uid] });
	});
}
