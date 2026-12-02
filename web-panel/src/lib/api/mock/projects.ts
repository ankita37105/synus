// Mock projects: a project is pinned to a server ('auto' pins on the first run), runs one task at a
// time (projectBusy, also used by chat sends in ./threads.ts) and can be archived.
import { S, save, rid, json, fail, strip, mine, node, type Owned } from './state';
import { route, type Handler } from './router';
import { OPEN } from './servers';
import type { Project } from '../types';

/** is another task of this project running (queued ones wait their turn)? */
export function projectBusy(projectId: string, exceptTaskId?: string) {
	const tids = new Set(S.threads.filter((x) => x.project_id === projectId).map((x) => x.id));
	return S.tasks.some((x) => x.id !== exceptTaskId && tids.has(x.thread_id) && OPEN.includes(x.status));
}
const slugify = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'project';

/** GET/POST /api/projects, PUT/PATCH/DELETE /api/projects/{id} */
export function registerProjectRoutes() {
	route('GET', '/api/projects', true, ({ uid }) => json(200, { projects: mine(S.projects, uid).map(strip) }));
	route('POST', '/api/projects', true, ({ uid, body }) => {
		const name = String(body.name ?? '').trim();
		if (!name || name.length > 80) return fail(400, 'invalid_name', 'Give the project a name (up to 80 characters).');
		if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'That server does not exist.');
		let slug = slugify(name);
		const taken = new Set(mine(S.projects, uid).map((p) => p.slug));
		for (let i = 2; taken.has(slug); i++) slug = `${slugify(name)}-${i}`;
		const now = new Date().toISOString();
		const p: Owned<Project> = { id: rid('prj'), user_id: uid, name, slug, node_id: body.node_id ?? null, status: 'active', max_parallel: 4, created_at: now, updated_at: now };
		S.projects.push(p);
		save();
		return json(201, { project: strip(p) });
	});
	// the hub accepts PATCH and PUT for project edits
	const updateProjectRoute: Handler = ({ uid, body, m }) => {
		const p = S.projects.find((x) => x.id === m[1] && x.user_id === uid);
		if (!p) return fail(404, 'not_found', 'Project not found.');
		if ('name' in body) {
			const name = String(body.name ?? '').trim();
			if (!name || name.length > 80) return fail(400, 'invalid_name', 'Give the project a name (up to 80 characters).');
			p.name = name;
		}
		if (body.max_parallel !== undefined) {
			const n = Number(body.max_parallel);
			if (!Number.isInteger(n) || n < 1 || n > 32) return fail(400, 'invalid_max_parallel', 'Pick a whole number from 1 to 32.');
			p.max_parallel = n;
		}
		if (body.status !== undefined) {
			if (body.status !== 'active' && body.status !== 'archived') return fail(400, 'invalid_status', 'Status must be active or archived.');
			p.status = body.status;
		}
		if ('node_id' in body && body.node_id !== p.node_id) {
			if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'That server does not exist.');
			if (projectBusy(p.id)) return fail(409, 'project_busy', 'A task in this project is still running. Move it when the task finishes.');
			p.node_id = body.node_id ?? null;
		}
		p.updated_at = new Date().toISOString();
		save();
		return json(200, { project: strip(p) });
	};
	route('PUT', '/api/projects/([^/]+)', true, updateProjectRoute);
	route('PATCH', '/api/projects/([^/]+)', true, updateProjectRoute);
	route('DELETE', '/api/projects/([^/]+)', true, ({ uid, m }) => {
		if (!S.projects.some((x) => x.id === m[1] && x.user_id === uid)) return fail(404, 'not_found', 'Project not found.');
		S.projects = S.projects.filter((x) => x.id !== m[1]);
		for (const t of S.threads) if (t.project_id === m[1]) t.project_id = null;
		for (const b of S.bots) if (b.project_id === m[1]) b.project_id = null;
		save();
		return json(204);
	});
}
