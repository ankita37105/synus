// Dev mock (VITE_MOCK=1, `npm run dev:mock`): an in-browser Synus hub so the whole
// UI can be demoed without the backend. It implements the contract in
// docs/SYNUS-API.md: cookie sessions + CSRF header, account/sessions, admin and
// announcements, nodes (host-key confirm, install progress, key fingerprints), sealed
// secrets (the ciphertext is genuinely opened with a mock node key and the v1 envelope
// is validated like a real node would), projects (pinned to a server, 'auto' server choice,
// 409 no_server_available / project_busy, a per-project task lock), threads, and a scripted
// streaming task that can delegate a child task to another server.
//
// Cloud mode (v3.1): keys with meta.storage "hub" are accepted as plain values over the
// "HTTPS" call and kept ONLY IN MEMORY (never in localStorage); GET /api/models, POST
// /api/secrets/{id}/test, runs with node_id "cloud" (also the fallback of "auto" when no server
// qualifies) that stream text, run a fake web_search and create a fake .docx (a `file` event),
// and files CRUD. File contents live in memory; only their metadata is persisted.
//
// State persists in localStorage under synus.mock.state and stands in for the hub DB:
// passwords are stored as PBKDF2 hashes, session tokens as SHA-256 hashes, and it never
// contains secret values. The session cookie (`synus_session`) is a plain JS-visible
// cookie here only because a mock cannot set HttpOnly; the real hub does.
//
// Admin rule (same as the hub): the first account ever registered is an admin.
// Test hooks live on window.__synusMock (./testHooks.ts). Module map: ./README.md.
//
// This file assembles the route table: domain modules export register functions and they are
// called below in a fixed order (mockFetch tries routes in registration order).
import { sleep, fail } from './state';
import { routes } from './router';
import { authenticate, registerAuthRoutes } from './auth';
import { registerServerRoutes } from './servers';
import { registerSubmocks, registerMemoryAndPools } from './submocks';
import { registerSecretListRoute, registerSecretRoutes } from './secrets';
import { registerProjectRoutes } from './projects';
import { registerThreadRoutes } from './threads';
import { registerBotRoutes } from './bots';
import { registerChannelRoutes } from './channels';
import { registerFileRoutes } from './files';
import { registerTaskRoutes } from './tasks';
import { registerConnectorRoutes } from './connectors';
import { registerTemplateRoutes } from './templates';
import { registerScheduleRoutes } from './schedules';
import { registerRoutinesMock } from './routines';
import { registerAccountRoutes } from './account';
import { registerAdminRoutes, registerReleaseRoutes } from './admin';
import { registerBotControlsMock } from './botControls';
import { registerGatewayBotsMock } from './gatewayBots';
import { registerBoardRoutes } from './board';
import { registerReactionRoutes } from './reactions';
import { registerSearchRoutes } from './search';
import { installTestHooks } from './testHooks';

export { MockSocket } from './socket';

// ---- route table (order matters: first match wins) ----
registerAuthRoutes(); // health, register, login, logout, me, agent profile
registerServerRoutes(); // /api/nodes core
registerSubmocks(); // settings, nodes extras, fleet, fleetView, missions, agents, agent admin
registerSecretListRoute(); // GET /api/secrets
registerMemoryAndPools(); // shared memory, model pools
registerSecretRoutes(); // secrets CRUD + key test + GET /api/models
registerProjectRoutes();
registerBotRoutes(); // bots, folders, DMs
registerChannelRoutes(); // channels + bot-link exchanges (Phase 3)
registerThreadRoutes(); // chats + messages (starts runs; channel sends and bot handoffs go to channels.ts)
registerFileRoutes();
registerTaskRoutes();
registerConnectorRoutes();
registerTemplateRoutes(); // bot templates: gallery, export, share links, install, propose, public /api/t/{link}
registerScheduleRoutes(); // schedules + rules
registerRoutinesMock(); // routines, triggers, bot usage, move-to-routine
registerAccountRoutes(); // sessions, password, account delete, announcements
registerAdminRoutes();
registerReleaseRoutes();
registerReactionRoutes(); // emoji reactions on messages
registerSearchRoutes(); // palette message search
registerBoardRoutes(); // Phase 6: boards, work log, brief, Inbox
registerGatewayBotsMock(); // Phase 7: which bot answers on Telegram / Discord / Slack
registerBotControlsMock(); // bot rules / connector access / reviews / transcribe (Phase 4); keep last

export async function mockFetch(input: string, init: RequestInit = {}): Promise<Response> {
	await sleep(60 + Math.random() * 120);
	const url = new URL(input, location.origin);
	const method = (init.method ?? 'GET').toUpperCase();
	const headers = new Headers(init.headers as HeadersInit | undefined);
	// Cookie auth only: the session comes from the synus_session cookie.
	const auth = await authenticate();
	let body: Record<string, any> = {};
	const form = init.body instanceof FormData ? init.body : undefined;
	if (typeof init.body === 'string') {
		try {
			body = JSON.parse(init.body);
		} catch {
			return fail(400, 'invalid_json', 'Malformed request body.');
		}
	}
	for (const r of routes) {
		if (r.method !== method) continue;
		const m = url.pathname.match(r.re);
		if (!m) continue;
		if (r.auth) {
			if (!auth) return fail(401, 'unauthorized', 'Please log in.');
			if (auth.user.suspended) return fail(403, 'account_suspended', 'This account has been suspended.');
			// like the hub: cookie-authenticated mutations must carry the CSRF header
			if (method !== 'GET' && method !== 'HEAD' && headers.get('x-synus-csrf') !== '1')
				return fail(403, 'csrf_rejected', 'Missing CSRF header.');
			auth.session.last_seen_at = Date.now();
		}
		return r.h({ uid: auth?.user.id ?? '', sid: auth?.session.id ?? '', body, ...(form ? { form } : {}), m, q: url.searchParams });
	}
	return fail(404, 'not_found', `No route for ${method} ${url.pathname}`);
}

// ---- test hooks (mock mode only; used by the e2e tests) ----
installTestHooks();
