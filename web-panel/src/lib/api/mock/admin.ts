// Mock admin (first registered account is an admin): stats, users (suspend), announcements, and
// hub releases (rollback / pin / staged rollout). Account metadata and counts only: no secrets,
// chats or tokens. Releases are in memory and reset on reload.
import { S, save, rid, json, fail, type MockUser } from './state';
import { route } from './router';
import type { AdminUser, Announcement } from '../types';

const adminUser = (u: MockUser): AdminUser => ({
	id: u.id,
	email: u.email,
	name: u.name,
	created_at: u.created_at,
	is_admin: u.is_admin,
	suspended: u.suspended,
	nodes: S.nodes.filter((n) => n.user_id === u.id).length
});

const isAdmin = (uid: string) => !!S.users.find((x) => x.id === uid)?.is_admin;
const forbidden = () => fail(403, 'forbidden', 'Admins only.');
function checkAnnouncement(b: Record<string, any>, partial: boolean): Response | null {
	if (!partial || 'title' in b) {
		const t = String(b.title ?? '').trim();
		if (t.length < 1 || t.length > 120) return fail(400, 'invalid_title', 'Title must be 1-120 characters.');
	}
	if ('body' in b && String(b.body ?? '').length > 4000) return fail(400, 'invalid_body', 'Body must be at most 4000 characters.');
	if ('level' in b && b.level !== 'info' && b.level !== 'warn') return fail(400, 'invalid_level', 'Level must be info or warn.');
	return null;
}

/** /api/admin/stats, users, suspend, announcements CRUD */
export function registerAdminRoutes() {
	route('GET', '/api/admin/stats', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		const midnight = new Date();
		midnight.setUTCHours(0, 0, 0, 0);
		return json(200, {
			users: S.users.length,
			suspended_users: S.users.filter((x) => x.suspended).length,
			nodes: { online: S.nodes.filter((n) => n.status === 'online').length, total: S.nodes.length },
			tasks_today: S.tasks.filter((t) => Number(t.started_at) >= midnight.getTime()).length
		});
	});
	route('GET', '/api/admin/users', true, ({ uid, q }) => {
		if (!isAdmin(uid)) return forbidden();
		const needle = (q.get('q') ?? '').trim().toLowerCase();
		const users = S.users.filter((u) => !needle || u.email.toLowerCase().includes(needle) || u.name.toLowerCase().includes(needle));
		return json(200, { users: users.map(adminUser), total: users.length });
	});
	route('POST', '/api/admin/users/([^/]+)/(suspend|unsuspend)', true, ({ uid, m }) => {
		if (!isAdmin(uid)) return forbidden();
		const u = S.users.find((x) => x.id === m[1]);
		if (!u) return fail(404, 'not_found', 'User not found.');
		if (m[2] === 'suspend') {
			if (u.is_admin) return fail(409, 'cannot_suspend_admin', 'Admins cannot be suspended.');
			u.suspended = true;
			S.sessions = S.sessions.filter((x) => x.user_id !== u.id);
		} else u.suspended = false;
		save();
		return json(200, adminUser(u));
	});

	route('GET', '/api/admin/announcements', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		return json(200, { announcements: [...S.announcements].sort((x, y) => Date.parse(y.created_at as string) - Date.parse(x.created_at as string)) });
	});
	route('POST', '/api/admin/announcements', true, ({ uid, body }) => {
		if (!isAdmin(uid)) return forbidden();
		const bad = checkAnnouncement(body, false);
		if (bad) return bad;
		const now = new Date().toISOString();
		const a: Announcement = {
			id: rid('ann'),
			title: String(body.title).trim(),
			body: String(body.body ?? ''),
			level: body.level === 'warn' ? 'warn' : 'info',
			active: body.active !== false,
			created_at: now,
			updated_at: now
		};
		S.announcements.push(a);
		save();
		return json(201, a);
	});
	route('PUT', '/api/admin/announcements/([^/]+)', true, ({ uid, body, m }) => {
		if (!isAdmin(uid)) return forbidden();
		const a = S.announcements.find((x) => x.id === m[1]);
		if (!a) return fail(404, 'not_found', 'Announcement not found.');
		const bad = checkAnnouncement(body, true);
		if (bad) return bad;
		if ('title' in body) a.title = String(body.title).trim();
		if ('body' in body) a.body = String(body.body ?? '');
		if ('level' in body) a.level = body.level;
		if ('active' in body) a.active = !!body.active;
		a.updated_at = new Date().toISOString();
		save();
		return json(200, a);
	});
	route('DELETE', '/api/admin/announcements/([^/]+)', true, ({ uid, m }) => {
		if (!isAdmin(uid)) return forbidden();
		if (!S.announcements.some((x) => x.id === m[1])) return fail(404, 'not_found', 'Announcement not found.');
		S.announcements = S.announcements.filter((x) => x.id !== m[1]);
		save();
		return json(204);
	});
}

/** /api/admin/releases: list, rollback, pin, and the staged rollout (canary first, pause on failure) */
export function registerReleaseRoutes() {
	const day = 86400;
	const now = Math.floor(Date.now() / 1000);
	const mk = (a: string, l: string, ago: number) => ({ id: a + '__' + l, agent_version: a, link_version: l, added_at: now - ago * day });
	const rel = [mk('0.1.2', '0.1.2', 1), mk('0.1.1', '0.1.1', 8), mk('0.1.0', '0.1.0', 20)];
	let activeId = rel[0]!.id;
	const view = () => rel.map((r, i) => ({ ...r, ...(i === 0 ? { latest: true } : {}), ...(r.id === activeId ? { active: true } : {}) }));
	route('GET', '/api/admin/releases', true, ({ uid }) => (isAdmin(uid) ? json(200, { releases: view() }) : forbidden()));
	route('POST', '/api/admin/releases/rollback', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		const prev = rel[rel.findIndex((r) => r.id === activeId) + 1];
		if (!prev) return fail(409, 'no_previous', 'there is no earlier release to roll back to');
		activeId = prev.id;
		return json(200, { release: view().find((r) => r.id === activeId) });
	});
	route('POST', '/api/admin/releases/pin', true, ({ uid, body }) => {
		if (!isAdmin(uid)) return forbidden();
		const id = (body as { id?: string } | undefined)?.id;
		if (!rel.some((r) => r.id === id)) return fail(404, 'release_not_found', 'no such archived release');
		activeId = id as string;
		return json(200, { release: view().find((r) => r.id === activeId) });
	});
	route('DELETE', '/api/admin/releases/pin', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		activeId = rel[0]!.id;
		return json(200, { ok: true });
	});
	// Staged rollout: canary first, pause on failure (resume / skip).
	const ro = { enabled: true, release_id: rel[0]!.id, phase: 'canary', soak_seconds: 900, canary_nodes: [] as string[], canaries: [] as string[], healthy: {} as Record<string, number> } as Record<string, any>;
	route('GET', '/api/admin/releases/rollout', true, ({ uid }) => (isAdmin(uid) ? json(200, { rollout: ro }) : forbidden()));
	route('PUT', '/api/admin/releases/rollout', true, ({ uid, body }) => {
		if (!isAdmin(uid)) return forbidden();
		const b = (body ?? {}) as { soak_minutes?: number; canary_nodes?: string[] };
		if (b.soak_minutes && b.soak_minutes > 0) ro.soak_seconds = Math.floor(b.soak_minutes) * 60;
		ro.canary_nodes = b.canary_nodes ?? [];
		return json(200, { rollout: ro });
	});
	route('POST', '/api/admin/releases/rollout/resume', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		if (ro.phase !== 'paused') return fail(409, 'nothing_to_do', 'the release is not waiting on a canary');
		ro.phase = 'canary';
		ro.paused_reason = '';
		return json(200, { rollout: ro });
	});
	route('POST', '/api/admin/releases/rollout/skip', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		if (ro.phase === 'open') return fail(409, 'nothing_to_do', 'the release is not waiting on a canary');
		ro.phase = 'open';
		ro.paused_reason = '';
		return json(200, { rollout: ro });
	});
}
