// Mock secrets: sealed model / env secrets are genuinely opened with the mock node key and the v1
// envelope is validated like a real node would (./servers.ts keysFor); keys stored on Synus
// (meta.storage "hub") are kept as plain values in memory only (hubKeys in ./state.ts).
import { isValidSecretId } from '$lib/crypto/seal';
import { validateBaseUrl } from '$lib/util/url';
import { S, save, emit, json, fail, strip, mine, node, hubKeys, hubModelLists, svc, type Owned } from './state';
import { route } from './router';
import { keysFor } from './servers';
import { PROVIDERS, STYLES, badKey, isHub, listModels, manyModels, MODEL_LISTS } from './models';
import type { Secret } from '../types';

/** Test hook only: the last envelope each secret was opened with, value redacted. Never persisted. */
export const envelopeLog: Record<string, Record<string, unknown>> = {};

/**
 * What a real node does with a sealed blob: open it with its private key and validate the v1
 * envelope. Everything the node would trust comes from the envelope, so the checks below fail
 * loudly if the browser built it wrong (wrong id/kind/meta, replayed ts, bad value shape).
 */
async function openSealed(
	uid: string,
	kind: 'model' | 'env',
	secretId: string,
	label: string,
	meta: Record<string, any>,
	sealed: Record<string, string>
): Promise<Response | null> {
	const ids = Object.keys(sealed ?? {});
	if (ids.length === 0) return fail(400, 'no_targets', 'Select at least one server.');
	const commits: [string, number][] = [];
	const bad = (code: string, msg: string) => fail(400, code, msg);
	for (const id of ids) {
		const n = node(uid, id);
		if (!n || !n.pubkey) return bad('unknown_node', 'One of the selected servers is unavailable.');
		let plain = '';
		try {
			plain = (await keysFor(id)).open(sealed[id] as string);
		} catch {
			return bad('bad_ciphertext', 'The encrypted value could not be opened by that server.');
		}
		let env: Record<string, any>;
		try {
			env = JSON.parse(plain);
			if (!env || typeof env !== 'object' || Array.isArray(env)) throw new Error();
		} catch {
			return bad('bad_envelope', 'The encrypted value is not a valid envelope.');
		}
		if (env.v !== 1) return bad('bad_envelope', 'Unsupported envelope version.');
		if (typeof env.id !== 'string' || !isValidSecretId(env.id) || env.id !== secretId)
			return bad('envelope_mismatch', 'The envelope id does not match this secret.');
		if (env.kind !== kind) return bad('envelope_mismatch', 'The envelope kind does not match this secret.');
		if (env.label !== label) return bad('envelope_mismatch', 'The envelope label does not match this secret.');
		const now = Math.floor(Date.now() / 1000);
		if (!Number.isInteger(env.ts) || env.ts > now + 300) return bad('bad_envelope', 'The envelope timestamp is invalid.');
		const tsKey = `${secretId}:${id}`;
		if (env.ts < (S.envTs[tsKey] ?? 0)) return bad('replay_rejected', 'This envelope is older than the one already stored.');
		if (kind === 'model') {
			if (typeof env.value !== 'string' || !env.value) return bad('bad_payload', 'The key was empty.');
			if (typeof env.provider !== 'string' || env.provider !== meta.provider)
				return bad('envelope_mismatch', 'The envelope provider does not match.');
			if (env.base_url !== undefined && !/^https:\/\//i.test(String(env.base_url)))
				return bad('invalid_base_url', 'The node only accepts https base URLs.');
			if (meta.provider === 'custom' && !env.base_url) return bad('invalid_base_url', 'A custom provider needs a base URL.');
			for (const f of ['base_url', 'default_model'] as const)
				if ((env[f] ?? undefined) !== (meta[f] ?? undefined))
					return bad('envelope_mismatch', `The envelope ${f} does not match.`);
		} else {
			const v = env.value;
			if (!v || typeof v !== 'object' || typeof v.username !== 'string' || typeof v.password !== 'string' || !v.username || !v.password)
				return bad('bad_payload', 'Env secrets need a username and password.');
			if (typeof v.extra !== 'string') return bad('bad_payload', 'Env secrets need an extra field (may be empty).');
			if (env.site_url !== meta.site_url) return bad('envelope_mismatch', 'The envelope site_url does not match.');
		}
		commits.push([tsKey, env.ts]);
		envelopeLog[secretId] = { ...env, value: '[redacted]' };
		console.info(`[mock] node ${id} unlocked a ${kind} envelope for ${secretId}; value not logged`);
	}
	for (const [k, ts] of commits) S.envTs[k] = ts;
	return null;
}
function ackLater(uid: string, secretId: string, nodeIds: string[]) {
	nodeIds.forEach((nid, i) =>
		setTimeout(() => emit(uid, 'secret_ack', { secret_id: secretId, node_id: nid, ok: true }), 600 + i * 250)
	);
}

function createHubSecret(uid: string, body: Record<string, any>): Response {
	if (body.kind !== 'model') return fail(400, 'invalid_kind', 'Only model keys can be stored on Synus.');
	const meta = (body.meta ?? {}) as Record<string, any>;
	if (typeof body.value !== 'string' || !body.value.trim()) return fail(400, 'invalid_request', 'Paste your API key.');
	if (!PROVIDERS.includes(meta.provider)) return fail(400, 'invalid_provider', 'Unknown provider.');
	if (meta.api_style && !STYLES.includes(meta.api_style)) return fail(400, 'invalid_api_style', 'Unknown API style.');
	if (meta.provider === 'custom' || meta.base_url) {
		const bad = validateBaseUrl(String(meta.base_url ?? ''));
		if (bad) return fail(400, 'invalid_base_url', bad);
	}
	const now = new Date().toISOString();
	const s: Owned<Secret> = {
		id: body.id, user_id: uid, kind: 'model', label: String(body.label), nodes: [], created_at: now, updated_at: now,
		meta: {
			storage: 'hub', provider: meta.provider,
			api_style: meta.api_style ?? (meta.provider === 'anthropic' ? 'anthropic_messages' : 'openai_chat'),
			...(meta.base_url ? { base_url: meta.base_url } : {}),
			...(meta.default_model ? { default_model: meta.default_model } : {})
		}
	};
	hubKeys.set(s.id, body.value.trim());
	if (/many-models/i.test(body.value)) hubModelLists.set(s.id, manyModels());
	S.secrets.push(s);
	save();
	return json(201, { secret: strip(s) });
}

/** GET /api/secrets (registered on its own: the hub order puts it before the memory and pool routes) */
export function registerSecretListRoute() {
	route('GET', '/api/secrets', true, ({ uid }) => json(200, { secrets: mine(S.secrets, uid).map(strip) }));
}

/** POST /api/secrets, the hub key test, GET /api/models, PUT and DELETE /api/secrets/{id} */
export function registerSecretRoutes() {
	route('POST', '/api/secrets', true, async ({ uid, body }) => {
		if (body.kind !== 'model' && body.kind !== 'env') return fail(400, 'invalid_kind', 'Unknown secret kind.');
		if (!String(body.label ?? '').trim()) return fail(400, 'invalid_request', 'A label is required.');
		if (typeof body.id !== 'string' || !isValidSecretId(body.id)) return fail(400, 'invalid_id', 'A secret id generated by the browser is required.');
		if (S.secrets.some((x) => x.id === body.id)) return fail(409, 'id_taken', 'That secret id already exists.');
		if (body.meta?.storage === 'hub') return createHubSecret(uid, body);
		const bad = await openSealed(uid, body.kind, body.id, String(body.label), body.meta ?? {}, body.sealed);
		if (bad) return bad;
		const now = new Date().toISOString();
		const s: Owned<Secret> = { id: body.id, user_id: uid, kind: body.kind, label: body.label, meta: body.meta ?? {}, nodes: Object.keys(body.sealed), created_at: now, updated_at: now };
		S.secrets.push(s);
		save();
		ackLater(uid, s.id, s.nodes);
		return json(201, { secret: strip(s) });
	});
	route('POST', '/api/secrets/([^/]+)/test', true, ({ uid, m }) => {
		const s = S.secrets.find((x) => x.id === m[1] && x.user_id === uid);
		if (!s) return fail(404, 'not_found', 'Not found.');
		if (!isHub(s)) return fail(400, 'not_hub_key', 'Only keys stored on Synus can be tested here.');
		if (badKey(hubKeys.get(s.id))) return json(200, { ok: false, error: 'The provider rejected this key (401 Unauthorized).' });
		const provider = (s.meta as { provider: string }).provider;
		const models = /many-models/i.test(hubKeys.get(s.id) ?? '') ? manyModels() : (MODEL_LISTS[provider] ?? []);
		hubModelLists.set(s.id, models);
		return json(200, { ok: true, models });
	});
	route('GET', '/api/models', true, listModels);
	route('PUT', '/api/secrets/([^/]+)', true, async ({ uid, body, m }) => {
		const s = S.secrets.find((x) => x.id === m[1] && x.user_id === uid);
		if (!s) return fail(404, 'not_found', 'Not found.');
		if (isHub(s) && body.meta && !(typeof body.value === 'string' && body.value.trim())) {
			const o = (s.meta ?? {}) as Record<string, any>;
			const n = body.meta as Record<string, any>;
			if (['provider', 'base_url', 'api_style'].some((k) => (o[k] ?? '') !== (n[k] ?? '')))
				return fail(400, 'value_required', 'Re-enter the API key to change the provider, base URL or API style.');
		}
		if (isHub(s) && typeof body.value === 'string' && body.value.trim()) {
			hubKeys.set(s.id, body.value.trim());
			hubModelLists.delete(s.id);
		}
		if (body.sealed) {
			const bad = await openSealed(uid, s.kind, s.id, String(body.label ?? s.label), (body.meta ?? s.meta) as Record<string, any>, body.sealed);
			if (bad) return bad;
			const ids = Object.keys(body.sealed);
			s.nodes = [...new Set([...s.nodes, ...ids])];
			ackLater(uid, s.id, ids);
		}
		if (body.label) s.label = body.label;
		if (body.meta) s.meta = body.meta;
		s.updated_at = new Date().toISOString();
		save();
		return json(200, { secret: strip(s) });
	});
	route('DELETE', '/api/secrets/([^/]+)', true, ({ uid, m }) => {
		S.secrets = S.secrets.filter((x) => !(x.id === m[1] && x.user_id === uid));
		hubKeys.delete(m[1] as string);
		hubModelLists.delete(m[1] as string);
		svc.pools.dropSecret(m[1] as string);
		save();
		return json(204);
	});
}
