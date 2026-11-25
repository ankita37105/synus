// Minimal mock bots (GET /api/bots) for the Phase 3 channel and bot-to-bot screens: every account
// gets its default bot (named like the agent profile) plus six seeded helpers, so a channel can be
// filled to the cap of 6 and still have one bot left over. Persisted in localStorage under
// synus.mock.bots. Phase 1's full bots mock (create/patch/archive, folders) can replace this file;
// keep `botsOf()` / `botByHandle()` as the API channels.ts uses.
import { S, json } from './state';
import { route } from './router';
import type { HubBot } from '../channels';

const KEY = 'synus.mock.bots';

const SEED: { handle: string; name: string; label: string; shape: string; color: number }[] = [
	{ handle: 'eng', name: 'Engineer', label: 'Engineering', shape: 'square', color: 2 },
	{ handle: 'research', name: 'Researcher', label: 'Research', shape: 'blob', color: 3 },
	{ handle: 'writer', name: 'Writer', label: 'Content', shape: 'petal', color: 4 },
	{ handle: 'analyst', name: 'Analyst', label: 'Data', shape: 'diamond', color: 5 },
	{ handle: 'designer', name: 'Designer', label: 'Design', shape: 'hex', color: 7 },
	{ handle: 'ops', name: 'Ops', label: 'Operations', shape: 'ring', color: 8 }
];

function load(): Record<string, HubBot[]> {
	try {
		const raw = globalThis.localStorage?.getItem(KEY);
		const v = raw ? JSON.parse(raw) : null;
		return v && typeof v === 'object' ? v : {};
	} catch {
		return {};
	}
}
const store: Record<string, HubBot[]> = load();
function persist() {
	try {
		globalThis.localStorage?.setItem(KEY, JSON.stringify(store));
	} catch {
		/* ignore */
	}
}

const slug = (s: string) =>
	s
		.toLowerCase()
		.normalize('NFKD')
		.replace(/[^a-z0-9]+/g, '')
		.slice(0, 24) || 'synus';

/** The user's bots, default first (created on first use). */
export function botsOf(uid: string): HubBot[] {
	let list = store[uid];
	if (!list?.length) {
		const agent = S.agents[uid]?.name?.trim() || 'Synus';
		list = [
			{ id: `bot_${uid.slice(-6)}_d`, handle: slug(agent), name: agent, label: 'Assistant', avatar: { shape: 'orb', color: 6 }, is_default: true, dm_thread_id: null },
			...SEED.map((b) => ({ id: `bot_${uid.slice(-6)}_${b.handle}`, handle: b.handle, name: b.name, label: b.label, avatar: { shape: b.shape, color: b.color }, is_default: false, dm_thread_id: null }))
		];
		store[uid] = list;
		persist();
	}
	return list;
}

export const defaultBot = (uid: string): HubBot => botsOf(uid)[0]!;
export const botById = (uid: string, id: string) => botsOf(uid).find((b) => b.id === id);
export const botByHandle = (uid: string, handleOrId: string) => {
	const h = handleOrId.replace(/^@/, '').toLowerCase();
	return botsOf(uid).find((b) => b.handle.toLowerCase() === h || b.id === handleOrId);
};

/** GET /api/bots */
export function registerBotRosterRoutes() {
	route('GET', '/api/bots', true, ({ uid }) => json(200, { bots: botsOf(uid), folders: [] }));
}
