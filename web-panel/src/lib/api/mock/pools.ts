// Mock (VITE_MOCK=1) for model pools: GET/POST /api/pools, PUT/DELETE /api/pools/{id},
// POST /api/pools/{id}/test, GET /api/pools/{id}/health. In memory per user (a reload resets it).
//
// Health is derived from the key's plain value the way mock.ts treats keys:
//   value contains "bad" / "invalid"  -> auth_failed (401 on test)
//   value contains "limited"          -> cooldown (429 on test) until 45 s from the first look
//   anything else                     -> ok, latency 120 ms + 80 ms per position
type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray }) => Promise<Response> | Response;

interface MemberRow {
	secret_id: string;
	model: string;
	weight: number;
	priority: number;
	enabled: boolean;
	rpm_limit?: number;
	tpm_limit?: number;
}
interface PoolRow {
	id: string;
	user_id: string;
	alias: string;
	strategy: string;
	allowed_fails: number;
	cooldown_s: number;
	retry_budget: number;
	members: MemberRow[];
	created_at: string;
}
interface KeyInfo {
	id: string;
	label: string;
	hub: boolean;
}

export interface PoolsMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
	/** the user's model keys */
	keys(uid: string): KeyInfo[];
	/** the plain value of a key stored on Synus (memory only) */
	keyValue(id: string): string | undefined;
}

const ALIAS = /^[a-z0-9._-]{1,32}$/;
const STRATEGIES = ['priority', 'weighted', 'least_busy', 'latency'];

export function registerPoolsMock(ctx: PoolsMockCtx) {
	const { route, json, fail } = ctx;
	const pools: PoolRow[] = [];
	const coolSince = new Map<string, number>();
	let n = 0;

	const mineP = (uid: string) => pools.filter((p) => p.user_id === uid);
	const view = (uid: string, p: PoolRow) => {
		const keys = ctx.keys(uid);
		const { user_id: _u, ...rest } = p;
		return {
			...rest,
			members: p.members.map((m) => {
				const k = keys.find((x) => x.id === m.secret_id);
				return { ...m, storage: k ? (k.hub ? 'hub' : 'node') : '', label: k?.label ?? '' };
			})
		};
	};
	const kind = (id: string): 'bad' | 'limited' | 'ok' => {
		const v = ctx.keyValue(id) ?? '';
		return /bad|invalid/i.test(v) ? 'bad' : /limited/i.test(v) ? 'limited' : 'ok';
	};

	function build(uid: string, base: PoolRow | null, b: Body): { p?: PoolRow; err?: Response } {
		const alias = String(b.alias ?? base?.alias ?? '').trim().toLowerCase();
		if (alias === 'auto') return { err: fail(400, 'alias_reserved', '"auto" is reserved for the built-in Auto model') };
		if (!ALIAS.test(alias)) return { err: fail(400, 'invalid_alias', 'alias must be 1-32 characters of a-z, 0-9, dot, dash or underscore') };
		const strategy = String(b.strategy ?? base?.strategy ?? 'priority').toLowerCase();
		if (!STRATEGIES.includes(strategy)) return { err: fail(400, 'invalid_strategy', 'strategy must be priority, weighted, least_busy or latency') };
		const allowed = Number(b.allowed_fails ?? base?.allowed_fails ?? 3);
		const cool = Number(b.cooldown_s ?? base?.cooldown_s ?? 60);
		const retry = Number(b.retry_budget ?? base?.retry_budget ?? 2);
		if (!(allowed >= 1 && allowed <= 100 && cool >= 1 && cool <= 3600 && retry >= 0 && retry <= 10))
			return { err: fail(400, 'invalid_settings', 'allowed_fails 1-100, cooldown_s 1-3600, retry_budget 0-10') };
		let members = base?.members ?? [];
		if (Array.isArray(b.members)) {
			if (b.members.length > 16) return { err: fail(400, 'too_many_members', 'a pool holds at most 16 members') };
			const keys = ctx.keys(uid);
			const seen = new Set<string>();
			members = [];
			for (const mi of b.members as Body[]) {
				if (!keys.some((k) => k.id === mi.secret_id)) return { err: fail(404, 'secret_not_found', 'a member names a model key that does not exist') };
				const model = String(mi.model ?? '').trim();
				if (!model) return { err: fail(400, 'invalid_member', 'each member needs a model name (up to 200 characters)') };
				if (seen.has(`${mi.secret_id}|${model}`)) return { err: fail(400, 'invalid_member', 'the same key and model appear twice') };
				seen.add(`${mi.secret_id}|${model}`);
				const weight = Number(mi.weight ?? 1);
				const priority = Number(mi.priority ?? 0);
				if (!(weight >= 1 && weight <= 1000) || !(priority >= -1000 && priority <= 1000))
					return { err: fail(400, 'invalid_member', 'weight must be 1-1000 and priority -1000..1000') };
				members.push({
					secret_id: mi.secret_id, model, weight, priority, enabled: mi.enabled !== false,
					...(mi.rpm_limit ? { rpm_limit: Number(mi.rpm_limit) } : {}),
					...(mi.tpm_limit ? { tpm_limit: Number(mi.tpm_limit) } : {})
				});
			}
		}
		if (members.length === 0) return { err: fail(400, 'pool_empty', 'a pool needs at least one member') };
		if (mineP(uid).some((x) => x.alias === alias && x.id !== base?.id)) return { err: fail(409, 'alias_taken', 'you already have a pool with that alias') };
		return {
			p: {
				id: base?.id ?? `pool-${++n}`, user_id: uid, alias, strategy, allowed_fails: allowed, cooldown_s: cool, retry_budget: retry, members,
				created_at: base?.created_at ?? new Date().toISOString()
			}
		};
	}

	route('GET', '/api/pools', ({ uid }) => json(200, { pools: mineP(uid).map((p) => view(uid, p)) }));
	route('POST', '/api/pools', ({ uid, body }) => {
		if (body.alias == null) return fail(400, 'invalid_alias', 'alias is required');
		if (!Array.isArray(body.members) || body.members.length === 0) return fail(400, 'pool_empty', 'a pool needs at least one member');
		if (mineP(uid).length >= 20) return fail(409, 'too_many_pools', 'at most 20 pools per account');
		const r = build(uid, null, body);
		if (r.err) return r.err;
		pools.push(r.p!);
		return json(201, { pool: view(uid, r.p!) });
	});
	route('PUT', '/api/pools/([^/]+)', ({ uid, body, m }) => {
		const cur = mineP(uid).find((x) => x.id === m[1]);
		if (!cur) return fail(404, 'pool_not_found', 'no such pool');
		const r = build(uid, cur, body);
		if (r.err) return r.err;
		pools[pools.indexOf(cur)] = r.p!;
		return json(200, { pool: view(uid, r.p!) });
	});
	route('DELETE', '/api/pools/([^/]+)', ({ uid, m }) => {
		const cur = mineP(uid).find((x) => x.id === m[1]);
		if (!cur) return fail(404, 'pool_not_found', 'no such pool');
		pools.splice(pools.indexOf(cur), 1);
		return json(204);
	});
	route('POST', '/api/pools/([^/]+)/test', ({ uid, m }) => {
		const p = mineP(uid).find((x) => x.id === m[1]);
		if (!p) return fail(404, 'pool_not_found', 'no such pool');
		const keys = ctx.keys(uid);
		const results = p.members.map((mem, i) => {
			const k = keys.find((x) => x.id === mem.secret_id);
			const base = { secret_id: mem.secret_id, model: mem.model };
			if (!k?.hub) return { ...base, ok: false, latency_ms: 0, error: 'This key is locked to your server, so Synus cannot test it from here.' };
			const s = kind(mem.secret_id);
			if (s === 'bad') return { ...base, ok: false, latency_ms: 90, error: 'The provider rejected this key (401 Unauthorized).' };
			if (s === 'limited') return { ...base, ok: false, latency_ms: 70, error: 'Rate limited by the provider (429).' };
			coolSince.delete(mem.secret_id);
			return { ...base, ok: true, latency_ms: 120 + i * 80 };
		});
		return json(200, { results });
	});
	route('GET', '/api/pools/([^/]+)/health', ({ uid, m }) => {
		const p = mineP(uid).find((x) => x.id === m[1]);
		if (!p) return fail(404, 'pool_not_found', 'no such pool');
		const keys = ctx.keys(uid);
		const members = p.members.map((mem, i) => {
			const k = keys.find((x) => x.id === mem.secret_id);
			const base = { secret_id: mem.secret_id, model: mem.model, enabled: mem.enabled, fails: 0, in_flight: 0, successes: 0, failures: 0 };
			if (!mem.enabled) return { ...base, state: 'off' };
			if (!k?.hub) return { ...base, state: 'server_locked' };
			const s = kind(mem.secret_id);
			if (s === 'bad') return { ...base, state: 'auth_failed', auth_failed: true, fails: 1, failures: 1, last_error: '401 Unauthorized' };
			if (s === 'limited') {
				const t = coolSince.get(mem.secret_id) ?? Date.now();
				coolSince.set(mem.secret_id, t);
				return { ...base, state: 'cooldown', fails: 3, failures: 3, cooldown_until: new Date(t + 45_000).toISOString(), last_error: '429 rate limited' };
			}
			return { ...base, state: 'ok', latency_ms: 120 + i * 80, successes: 5 };
		});
		return json(200, { pool_id: p.id, alias: p.alias, strategy: p.strategy, members });
	});

	return {
		/** the virtual entries GET /api/models adds */
		modelEntries: (uid: string) =>
			mineP(uid).map((p) => ({ secret_id: '', provider: 'pool', model: p.alias, label: `Pool: ${p.alias}`, storage: 'pool' as const, pool: true })),
		/** deleting a key removes its members (and a pool left empty goes with it) */
		dropSecret(id: string) {
			for (const p of [...pools]) {
				p.members = p.members.filter((x) => x.secret_id !== id);
				if (p.members.length === 0) pools.splice(pools.indexOf(p), 1);
			}
		}
	};
}
