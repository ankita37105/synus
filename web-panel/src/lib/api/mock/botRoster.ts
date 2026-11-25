// Bot roster for the Phase 3 channel and bot-to-bot mocks, backed by Phase 1's bots mock
// (mock/bots.ts, S.bots). The first time a channel / bot-message route needs the roster and the
// user still has only the default bot, six helper bots are added (so a channel can be filled to
// the cap of 6 with one bot left over). channels.ts uses botsOf() / botById() / botByHandle().
import { S, save, rid } from './state';
import { defaultBot as ownDefault } from './bots';
import type { HubBot } from '../channels';
import type { Bot, BotAvatarShape } from '../types';

const SEED: { handle: string; name: string; label: string; shape: BotAvatarShape; color: number }[] = [
	{ handle: 'eng', name: 'Engineer', label: 'Engineering', shape: 'square', color: 2 },
	{ handle: 'research', name: 'Researcher', label: 'Research', shape: 'blob', color: 3 },
	{ handle: 'writer', name: 'Writer', label: 'Content', shape: 'petal', color: 4 },
	{ handle: 'analyst', name: 'Analyst', label: 'Data', shape: 'diamond', color: 5 },
	{ handle: 'designer', name: 'Designer', label: 'Design', shape: 'hex', color: 7 },
	{ handle: 'ops', name: 'Ops', label: 'Operations', shape: 'ring', color: 8 }
];

export function seedHelpers(uid: string) {
	const def = ownDefault(uid);
	const mine = S.bots.filter((b) => b.user_id === uid);
	if (mine.length > 1) return;
	const t = Math.floor(Date.now() / 1000);
	SEED.forEach((s, i) => {
		if (mine.some((b) => b.handle === s.handle)) return;
		S.bots.push({
			...def,
			id: `${rid('bot')}_${s.handle}`, // the _handle suffix lets tests pick a bot's rows
			handle: s.handle,
			name: s.name,
			label: s.label,
			instructions: '',
			avatar: { shape: s.shape, color: s.color },
			is_default: false,
			dm_thread_id: null,
			sort: i + 1,
			created_at: t,
			updated_at: t,
			archived_at: null
		} as (typeof S.bots)[number]);
	});
	save();
}

const hub = (b: Bot): HubBot => ({
	id: b.id,
	handle: b.handle,
	name: b.name,
	label: b.label,
	avatar: b.avatar,
	is_default: b.is_default,
	dm_thread_id: b.dm_thread_id ?? null,
	archived_at: (b.archived_at as number | null | undefined) ?? null
});

/** The user's live bots, default first. */
export function botsOf(uid: string): HubBot[] {
	seedHelpers(uid);
	return S.bots
		.filter((b) => b.user_id === uid && !b.archived_at)
		.sort((a, b) => Number(b.is_default) - Number(a.is_default) || a.sort - b.sort || a.created_at - b.created_at)
		.map(hub);
}

export const defaultBot = (uid: string): HubBot => botsOf(uid)[0]!;
export const botById = (uid: string, id: string) => botsOf(uid).find((b) => b.id === id);
export const botByHandle = (uid: string, handleOrId: string) => {
	const h = handleOrId.replace(/^@/, '').toLowerCase();
	return botsOf(uid).find((b) => b.handle.toLowerCase() === h || b.id === handleOrId);
};

/** Kept for tests that registered the roster route directly; /api/bots now lives in bots.ts. */
export function registerBotRosterRoutes() {}
