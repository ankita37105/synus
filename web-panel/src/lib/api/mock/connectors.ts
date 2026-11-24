// Mock connectors (v3.2): fake OAuth (instant success) for Google / GitHub, remote MCP servers, the
// catalog (one-click remote / key / node-local connectors), read-only mode, and synus-keyd's
// activity log and private (zero-knowledge) mode.
import { urlPlaceholders } from '$lib/util/connectors';
import { S, save, rid, json, fail, strip, mine, type Owned } from './state';
import { route } from './router';
import { badKey } from './models';
import type { CatalogEntry, Connector } from '../types';

// ---- connectors (v3.2): fake OAuth (instant success), remote MCP servers, catalog ----
// Like the hub, tokens and keys are never kept: only metadata. Google is "configured" in the mock,
// GitHub is not (so the UI's "Not configured on this Synus yet" state is visible).
// The real catalog (connectors-catalog/catalog.json at the repo root). A glob (not a plain import) so a
// checkout that only has web-panel/ (the Docker build) still builds; the mock then has an empty catalog.
const catalogFiles = import.meta.glob('../../../../../connectors-catalog/catalog.json', {
	eager: true,
	import: 'default'
}) as Record<string, { connectors?: CatalogEntry[] }>;
const MOCK_CATALOG: CatalogEntry[] = Object.values(catalogFiles)[0]?.connectors ?? [];
// which providers the "hub" has OAuth credentials for; kept across reloads so a test can flip it
const ENABLED_KEY = 'synus.mock.connectors';
const connectorsEnabled: Record<string, boolean> = (() => {
	const base: Record<string, boolean> = { google: true, github: false };
	try {
		return { ...base, ...(JSON.parse(localStorage.getItem(ENABLED_KEY) ?? '{}') as Record<string, boolean>) };
	} catch {
		return base;
	}
})();
const GOOGLE_SCOPES = ['gmail.read', 'gmail.draft', 'gmail.send', 'calendar.read', 'calendar.events', 'drive.read', 'drive.upload'];
const TOOLS_BY_TYPE: Record<string, string[]> = {
	google: ['gmail_search', 'gmail_read', 'gmail_draft', 'gmail_send', 'calendar_list', 'calendar_create_event', 'calendar_update_event', 'drive_search', 'drive_read', 'drive_upload'],
	github: ['github_search', 'github_read', 'github_create_issue', 'github_comment']
};
const pubConnector = (c: Owned<Connector>) => {
	const out = strip(c);
	const pk = mockPrivate.get(c.id);
	return {
		...out,
		tool_count: (out.tools ?? []).length,
		private: !!pk,
		...(pk && pk.until * 1000 > Date.now() ? { unlocked_until: pk.until } : {})
	};
};
// private (zero-knowledge) mode, in memory like the rest of the mock: connector id -> key and lease end (unix s)
const mockPrivate = new Map<string, { key: string; until: number }>();
const unreachable = (url: string) => /unreachable|down\.|offline/i.test(url);

function addConnector(uid: string, c: Omit<Connector, 'id' | 'created_at' | 'status'>): Owned<Connector> {
	const row: Owned<Connector> = { id: rid('con'), user_id: uid, status: 'connected', created_at: new Date().toISOString(), ...c };
	S.connectors.push(row);
	save();
	return row;
}

/** test hook: turn Google / GitHub sign-in on or off (kept across reloads) */
export function setConnectorEnabled(type: string, on: boolean) {
	connectorsEnabled[type] = on;
	try {
		localStorage.setItem(ENABLED_KEY, JSON.stringify(connectorsEnabled));
	} catch {
		/* ignore */
	}
}

// synus-keyd: the activity log and private mode (sentences like "Gmail used by server vps-3 for send_email at 14:02")
function mockUse(uid: string, only: string) {
	const now = Math.floor(Date.now() / 1000);
	return mine(S.connectors, uid)
		.filter((c) => !only || c.id === only)
		.flatMap((c) => [
			{ at: now - 180, connector_id: c.id, connector_type: c.type, connector: c.label, node_id: 'node-demo', node_name: 'vps-3', tool: c.type === 'google' ? 'gmail_send' : 'search', purpose: 'mcp_call', ok: true },
			{ at: now - 3600, connector_id: c.id, connector_type: c.type, connector: c.label, node_id: '', tool: c.type === 'google' ? 'gmail_search' : 'search', purpose: 'mcp_call', ok: true }
		]);
}

/** /api/connectors: list, catalog, connect, MCP, OAuth start, test, read-only, delete, audit, private mode */
export function registerConnectorRoutes() {
	route('GET', '/api/connectors', true, ({ uid }) =>
		json(200, {
			connectors: mine(S.connectors, uid).map(pubConnector),
			available: [
				{ type: 'google', enabled: connectorsEnabled.google, scopes_available: GOOGLE_SCOPES },
				{ type: 'github', enabled: connectorsEnabled.github, scopes_available: ['repo', 'issues'] },
				{ type: 'mcp', enabled: true }
			]
		})
	);
	route('GET', '/api/connectors/catalog', true, () => json(200, { version: 1, catalog: MOCK_CATALOG }));
	route('POST', '/api/connectors/catalog/([^/]+)/connect', true, ({ uid, body, m }) => {
		const entry = MOCK_CATALOG.find((x) => x.id === m[1]);
		if (!entry) return fail(404, 'not_found', 'Unknown connector.');
		if (entry.kind === 'node_local') {
			const nodeId = String(body.node_id ?? '');
			if (!nodeId) return fail(400, 'node_required', 'Choose the server this connector should run on.');
			if (S.connectors.some((c) => c.user_id === uid && c.catalog_id === entry.id && c.node_id === nodeId))
				return fail(409, 'already_connected', `${entry.name} is already connected to that server.`);
			const row = addConnector(uid, { type: 'node_mcp', label: entry.name, scopes: [], catalog_id: entry.id, node_id: nodeId });
			return json(201, { connector: pubConnector(row) });
		}
		if (S.connectors.some((c) => c.user_id === uid && c.catalog_id === entry.id))
			return fail(409, 'already_connected', `${entry.name} is already connected.`);
		const params = (body.params && typeof body.params === 'object' ? body.params : {}) as Record<string, unknown>;
		for (const name of urlPlaceholders(entry)) {
			const v = String(params[name] ?? '').trim();
			if (!v || /[\s<>{}]/.test(v)) return fail(400, 'invalid_param', `Enter a valid value for ${name}.`);
		}
		if (entry.kind === 'remote_key') {
			const secret = String(body.secret ?? '').trim();
			if (!secret) return fail(400, 'missing_key', `Enter your ${entry.key_label ?? 'API key'}.`);
			if (badKey(secret)) return fail(400, 'connector_unreachable', `${entry.name} rejected this key.`);
		}
		const row = addConnector(uid, {
			type: 'mcp',
			label: entry.name,
			scopes: [],
			account: entry.kind === 'remote_oauth' ? 'you@example.com' : '',
			tools: ['search', 'read', 'create'].map((t) => `${entry.id}__${t}`),
			catalog_id: entry.id
		});
		if (entry.kind === 'remote_oauth') return json(200, { auth_url: `/settings/connectors?connected=${encodeURIComponent(entry.id)}` });
		return json(201, { connector: pubConnector(row) });
	});
	route('POST', '/api/connectors/mcp', true, ({ uid, body }) => {
		const label = String(body.label ?? '').trim();
		const url = String(body.url ?? '').trim();
		const auth = String(body.auth ?? 'none');
		if (!label) return fail(400, 'invalid_label', 'Give this server a name.');
		if (!/^https:\/\/[^/\s]+/i.test(url)) return fail(400, 'invalid_url', 'The server URL must start with https://.');
		if (!['none', 'bearer', 'header', 'oauth'].includes(auth)) return fail(400, 'invalid_auth', 'Unknown auth type.');
		if ((auth === 'bearer' || auth === 'header') && !String(body.secret ?? '').trim()) return fail(400, 'missing_key', 'Enter the key or token.');
		if (S.connectors.some((c) => c.user_id === uid && c.label === label)) return fail(409, 'duplicate_label', 'You already have a connector with that name.');
		if (unreachable(url)) return fail(502, 'connector_unreachable', 'Could not reach that server. Check the URL and try again.');
		const row = addConnector(uid, {
			type: 'mcp',
			label,
			scopes: [],
			account: auth === 'oauth' ? 'you@example.com' : '',
			tools: ['list', 'get', 'create'].map((t) => `${label}__${t}`)
		});
		// the real hub redirects to the server's sign-in; the mock "signs in" instantly
		if (auth === 'oauth') return json(200, { auth_url: `/settings/connectors?connected=mcp` });
		return json(201, { connector: pubConnector(row) });
	});
	route('POST', '/api/connectors/([^/]+)/start', true, ({ uid, body, m }) => {
		const type = m[1] as string;
		if (type !== 'google' && type !== 'github') return fail(404, 'not_found', 'Unknown connector type.');
		if (!connectorsEnabled[type]) return fail(409, 'not_configured', 'This connector is not configured on this Synus yet.');
		const scopes: string[] = Array.isArray(body.scopes) && body.scopes.length ? body.scopes : type === 'google' ? GOOGLE_SCOPES.filter((x) => !x.endsWith('send')) : ['repo'];
		// the real hub redirects to the provider; the mock "signs in" instantly
		addConnector(uid, {
			type,
			label: String(body.label ?? '').trim() || (type === 'google' ? 'Google' : 'GitHub'),
			account: type === 'google' ? 'you@gmail.example' : 'octo-you',
			scopes,
			tools: TOOLS_BY_TYPE[type] ?? []
		});
		return json(200, { auth_url: `/settings/connectors?connected=${type}` });
	});
	route('POST', '/api/connectors/([^/]+)/test', true, ({ uid, m }) => {
		const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
		if (!c) return fail(404, 'not_found', 'Connector not found.');
		if (c.status !== 'connected') return json(200, { ok: false, error: 'Sign in again to use this connector.' });
		return json(200, { ok: true, tools: c.tools ?? [] });
	});
	route('PATCH', '/api/connectors/([^/]+)', true, ({ uid, body, m }) => {
		const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
		if (!c) return fail(404, 'connector_not_found', 'Connector not found.');
		if (c.type !== 'mcp') return fail(400, 'read_only_unsupported', 'Read-only mode is only available for MCP connectors.');
		const on = !!(body as { read_only?: boolean } | undefined)?.read_only;
		c.scopes = (c.scopes ?? []).filter((s) => s !== 'read_only');
		if (on) c.scopes.push('read_only');
		save();
		return json(200, pubConnector(c));
	});
	route('DELETE', '/api/connectors/([^/]+)', true, ({ uid, m }) => {
		const i = S.connectors.findIndex((x) => x.id === m[1] && x.user_id === uid);
		if (i < 0) return fail(404, 'not_found', 'Connector not found.');
		S.connectors.splice(i, 1);
		save();
		return json(204);
	});
	route('GET', '/api/connectors/audit', true, ({ uid }) => json(200, { entries: mockUse(uid, '') }));
	route('GET', '/api/connectors/([^/]+)/usage', true, ({ uid, m }) => json(200, { entries: mockUse(uid, m[1]!) }));
	route('POST', '/api/connectors/([^/]+)/private', true, ({ uid, body, m }) => {
		const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
		if (!c) return fail(404, 'connector_not_found', 'Connector not found.');
		const until = Math.floor(Date.now() / 1000) + 900;
		mockPrivate.set(c.id, { key: String(body.key ?? ''), until });
		return json(200, { private: true, unlocked_until: until });
	});
	route('DELETE', '/api/connectors/([^/]+)/private', true, ({ m }) => {
		mockPrivate.delete(m[1]!);
		return json(200, { private: false });
	});
	route('POST', '/api/connectors/([^/]+)/unlock', true, ({ body, m }) => {
		const p = mockPrivate.get(m[1]!);
		if (!p) return fail(409, 'private_mode_state', 'This connector is not in private mode.');
		if (p.key !== String(body.key ?? '')) return fail(403, 'wrong_key', 'That key does not open this connector.');
		p.until = Math.floor(Date.now() / 1000) + 900;
		return json(200, { unlocked_until: p.until });
	});
	route('DELETE', '/api/connectors/([^/]+)/unlock', true, ({ m }) => {
		const p = mockPrivate.get(m[1]!);
		if (p) p.until = 0;
		return json(200, { unlocked_until: 0 });
	});
}
