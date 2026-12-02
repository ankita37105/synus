// Team sharing in the templates mock: an allow-list of existing account emails, exclusive with the public link.
import { beforeAll, describe, expect, it } from 'vitest';
import { routes } from './router';
import { S } from './state';
import { registerTemplateRoutes } from './templates';

beforeAll(() => {
	registerTemplateRoutes();
	for (const [id, email, name] of [
		['usr_own', 'own@example.com', 'Owner'],
		['usr_bob', 'bob@example.com', 'Bob'],
		['usr_cat', 'cat@example.com', 'Cat']
	] as const) {
		S.users.push({ id, email, name, created_at: '2026-01-01T00:00:00Z', password_hash: '', is_admin: false, suspended: false } as never);
	}
});

async function call(uid: string, method: string, path: string, body: Record<string, unknown> = {}) {
	const r = routes.find((x) => x.method === method && x.re.test(path));
	if (!r) throw new Error(`no route ${method} ${path}`);
	const res = await r.h({ uid, sid: 's', body, m: path.match(r.re)!, q: new URLSearchParams() });
	return { status: res.status, data: res.status === 204 ? null : await res.json() };
}

describe('template team sharing (mock)', () => {
	it('shares by exact account email, gates install, revokes, and is exclusive with the link', async () => {
		const exp = await call('usr_own', 'POST', '/api/bots/agent/template');
		expect(exp.status).toBe(201);
		const id = exp.data.template.id as string;
		expect(exp.data.template.visibility).toBe('private');

		// unknown, own and repeated emails are indistinguishable (no account oracle)
		for (const email of ['nobody@example.com', 'own@example.com', 'Nobody@example.com ']) {
			const r = await call('usr_own', 'POST', `/api/templates/${id}/shares`, { email });
			expect(r.status).toBe(200);
		}
		expect((await call('usr_own', 'POST', `/api/templates/${id}/shares`, { email: 'nope' })).data.error.code).toBe('invalid_email');
		expect((await call('usr_bob', 'POST', `/api/templates/${id}/shares`, { email: 'cat@example.com' })).status).toBe(404);

		const t = await call('usr_own', 'PUT', `/api/templates/${id}/visibility`, { visibility: 'team', emails: [' Bob@Example.com '] });
		expect(t.data.template.visibility).toBe('team');
		expect(t.data.template.shared_with).toHaveLength(1);

		expect((await call('usr_bob', 'GET', '/api/templates/shared')).data.templates.map((x: { id: string }) => x.id)).toEqual([id]);
		expect((await call('usr_cat', 'GET', '/api/templates/shared')).data.templates).toEqual([]);
		expect((await call('usr_bob', 'POST', '/api/templates/preview', { shared_id: id })).data.source).toBe('team');
		expect((await call('usr_cat', 'POST', '/api/templates/install', { shared_id: id })).status).toBe(404);

		// link is exclusive with team
		expect((await call('usr_own', 'PUT', `/api/templates/${id}/visibility`, { visibility: 'link' })).data.template.shared_with).toEqual([]);
		expect((await call('usr_bob', 'POST', '/api/templates/preview', { shared_id: id })).status).toBe(404);

		await call('usr_own', 'PUT', `/api/templates/${id}/visibility`, { visibility: 'team', emails: ['bob@example.com'] });
		const after = await call('usr_own', 'DELETE', `/api/templates/${id}/shares/bob@example.com`);
		expect(after.data.template.visibility).toBe('private');
		expect((await call('usr_bob', 'POST', '/api/templates/install', { shared_id: id })).status).toBe(404);
	});
});
