// Mock (VITE_MOCK=1) for GET/PATCH /api/me/settings. In memory per user (a reload resets it).
type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray }) => Promise<Response> | Response;
export interface SettingsMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
}

export function registerSettingsMock({ route, json, fail }: SettingsMockCtx): void {
	const auto = new Map<string, boolean>();
	route('GET', '/api/me/settings', ({ uid }) => json(200, { auto_update_servers: auto.get(uid) ?? true }));
	route('PATCH', '/api/me/settings', ({ uid, body }) => {
		if (typeof body.auto_update_servers !== 'boolean') return fail(400, 'invalid_request', 'nothing to change (auto_update_servers is required)');
		auto.set(uid, body.auto_update_servers);
		return json(200, { auto_update_servers: body.auto_update_servers });
	});
}
