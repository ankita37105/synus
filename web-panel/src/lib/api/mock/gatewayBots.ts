// Mock (VITE_MOCK=1) for Phase 7 "Answers as": which bot answers on each chat app of a server.
//   GET /api/nodes/{id}/gateway-bots            -> {platforms: [{platform, bot_id, bot_name, chosen}], supported}
//   PUT /api/nodes/{id}/gateway-bots {platform, bot_id}  (bot_id "" = the default bot)
//        -> the same plus {push: {state: pushed | offline | old_link | failed}}
// Choices live in localStorage (synus.mock.gatewaybots), per node and platform. Test hook
// (testHooks.ts): gatewayBotHooks.push / .supported steer what the "server" answers.
import { S, json, fail, node, mine } from './state';
import { route } from './router';
import { defaultBot } from './bots';

export const GATEWAY_PLATFORMS = ['telegram', 'discord', 'slack'] as const;
type Platform = (typeof GATEWAY_PLATFORMS)[number];

const KEY = 'synus.mock.gatewaybots';
type Store = Record<string, Partial<Record<Platform, string>>>;
const load = (): Store => {
	try {
		return JSON.parse(localStorage.getItem(KEY) ?? '{}') as Store;
	} catch {
		return {};
	}
};
const store: Store = load();
const persist = () => {
	try {
		localStorage.setItem(KEY, JSON.stringify(store));
	} catch {
		/* ignore */
	}
};

export const gatewayBotHooks = {
	/** what the push to the server reports after a save */
	push: 'pushed' as 'pushed' | 'offline' | 'old_link' | 'failed',
	/** false = the server's link is too old to be told (update the server) */
	supported: true,
	/** the last PUT body, to prove which bot was sent */
	lastPut: null as { platform: string; bot_id: string } | null
};

function view(uid: string, nodeId: string) {
	const def = defaultBot(uid);
	const bots = mine(S.bots, uid);
	return {
		supported: gatewayBotHooks.supported,
		platforms: GATEWAY_PLATFORMS.map((platform) => {
			const id = store[nodeId]?.[platform];
			const chosen = id ? bots.find((b) => b.id === id && !b.archived_at) : undefined;
			const b = chosen ?? def;
			return { platform, bot_id: b.id, bot_name: b.name, chosen: !!chosen };
		})
	};
}

export function registerGatewayBotsMock() {
	route('GET', '/api/nodes/([^/]+)/gateway-bots', true, ({ uid, m }) => {
		const id = decodeURIComponent(m[1]!);
		if (!node(uid, id)) return fail(404, 'node_not_found', 'No such server.');
		return json(200, view(uid, id));
	});
	route('PUT', '/api/nodes/([^/]+)/gateway-bots', true, ({ uid, m, body }) => {
		const id = decodeURIComponent(m[1]!);
		if (!node(uid, id)) return fail(404, 'node_not_found', 'No such server.');
		const platform = String(body.platform ?? '') as Platform;
		if (!GATEWAY_PLATFORMS.includes(platform)) return fail(400, 'invalid_platform', 'Platform must be telegram, discord or slack.');
		const botId = String(body.bot_id ?? '').trim();
		gatewayBotHooks.lastPut = { platform, bot_id: botId };
		if (!botId) {
			delete store[id]?.[platform];
		} else {
			const b = mine(S.bots, uid).find((x) => x.id === botId && !x.archived_at);
			if (!b) return fail(404, 'not_found', 'Bot not found.');
			(store[id] ??= {})[platform] = b.id;
		}
		persist();
		return json(200, { ...view(uid, id), push: { state: gatewayBotHooks.supported ? gatewayBotHooks.push : 'old_link' } });
	});
}
