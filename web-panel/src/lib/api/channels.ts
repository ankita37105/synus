// Channels (group chats of up to 6 bots) and bot-to-bot messages: REST client, types and the
// parser for system-line `meta` (docs/specs/PHASE3-BOT-MESSAGING.md sections 2 and 6).
// A channel is a thread with kind "channel"; sending uses the normal POST /api/threads/{id}/messages.
import { request } from './client';
import type { Message } from './types';
import type { BotColor, BotLook, BotShape, BotSummary } from '$lib/bots/types';
import { isBotColor, isBotShape } from '$lib/bots/look';

/** Hub bot (GET /api/bots, the subset the channel UI needs). */
export interface HubBot {
	id: string;
	handle: string;
	name: string;
	label?: string;
	avatar?: { shape?: string; color?: number } | null;
	is_default?: boolean;
	dm_thread_id?: string | null;
	archived_at?: number | null;
}

export interface ChannelMember {
	bot_id: string;
	handle: string;
	name: string;
	label?: string;
	avatar?: { shape?: string; color?: number } | null;
	lead: boolean;
	joined_at?: string | number;
}

export interface Channel {
	/** = the thread id */
	id: string;
	name: string;
	lead_bot_id: string | null;
	last_preview?: string;
	updated_at: string | number;
	created_at: string | number;
	members: ChannelMember[];
}

export interface BotLinkRow {
	id: string;
	from_bot_id: string;
	to_bot_id: string;
	kind: 'message' | 'reply' | string;
	text: string;
	status: 'sent' | 'delivered' | 'answered' | 'blocked' | string;
	created_at: string | number;
}

/** The most bots a channel can hold (409 channel_full past it). */
export const CHANNEL_CAP = 6;

export const channelsApi = {
	list: async () => (await request<{ channels: Channel[] }>('/api/channels')).channels ?? [],
	create: async (b: { name: string; bot_ids: string[]; lead_bot_id?: string }) =>
		(await request<{ channel: Channel }>('/api/channels', { method: 'POST', body: b })).channel,
	get: async (id: string) => (await request<{ channel: Channel }>(`/api/channels/${encodeURIComponent(id)}`)).channel,
	rename: async (id: string, name: string) =>
		(await request<{ channel: Channel }>(`/api/channels/${encodeURIComponent(id)}`, { method: 'PATCH', body: { name } })).channel,
	addMember: async (id: string, botId: string) =>
		(await request<{ channel: Channel }>(`/api/channels/${encodeURIComponent(id)}/members`, { method: 'POST', body: { bot_id: botId } }))
			.channel,
	removeMember: async (id: string, botId: string) =>
		(
			await request<{ channel: Channel }>(
				`/api/channels/${encodeURIComponent(id)}/members/${encodeURIComponent(botId)}`,
				{ method: 'DELETE' }
			)
		).channel,
	setLead: async (id: string, botId: string) =>
		(await request<{ channel: Channel }>(`/api/channels/${encodeURIComponent(id)}/lead`, { method: 'PUT', body: { bot_id: botId } }))
			.channel,
	exchange: async (linkId: string) =>
		(await request<{ links: BotLinkRow[] }>(`/api/bot-links/${encodeURIComponent(linkId)}/exchange`)).links ?? [],
	/** every message between two bots, both directions, oldest first (the pair view) */
	pair: async (botId: string, otherId: string) =>
		(await request<{ links: BotLinkRow[] }>(`/api/bots/${encodeURIComponent(botId)}/links?with=${encodeURIComponent(otherId)}`)).links ?? [],
	/** every bot, archived ones too (old timeline lines still name them) */
	bots: async () => (await request<{ bots: HubBot[] }>('/api/bots?archived=1')).bots ?? []
};

// ---- system line meta ----

export type MetaLine = 'messaged' | 'message_from' | 'exchange' | 'guard' | 'joined' | 'left' | 'lead' | 'picked';
const LINES: readonly MetaLine[] = ['messaged', 'message_from', 'exchange', 'guard', 'joined', 'left', 'lead', 'picked'];

export interface MessageMeta {
	line: MetaLine;
	bots: string[];
	link_id?: string;
	text?: string;
	count?: number;
	code?: string;
}

/**
 * The system-line data of a message, or null. `meta` arrives as a JSON string from the hub
 * ("" = none) or already as an object (mock, events); anything malformed is ignored.
 */
export function parseMeta(meta: Message['meta'] | undefined): MessageMeta | null {
	let raw: unknown = meta;
	if (typeof raw === 'string') {
		if (!raw.trim()) return null;
		try {
			raw = JSON.parse(raw);
		} catch {
			return null;
		}
	}
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const o = raw as Record<string, unknown>;
	const line = o.line;
	if (typeof line !== 'string' || !(LINES as readonly string[]).includes(line)) return null;
	const out: MessageMeta = {
		line: line as MetaLine,
		bots: Array.isArray(o.bots) ? o.bots.filter((b): b is string => typeof b === 'string') : []
	};
	if (typeof o.link_id === 'string' && o.link_id) out.link_id = o.link_id;
	if (typeof o.text === 'string') out.text = o.text;
	if (typeof o.count === 'number' && Number.isFinite(o.count)) out.count = o.count;
	if (typeof o.code === 'string') out.code = o.code;
	return out;
}

/** The meta line of a message when it is a system line the timeline draws as a SystemLine. */
export function systemLineOf(m: Pick<Message, 'role' | 'meta'>): MessageMeta | null {
	if (m.role !== 'system') return null;
	return parseMeta(m.meta);
}

// ---- hub bot -> UI bot ----

export function lookOf(avatar: HubBot['avatar']): BotLook {
	const shape: BotShape = isBotShape(avatar?.shape) ? (avatar!.shape as BotShape) : 'orb';
	const color: BotColor = isBotColor(avatar?.color) ? (avatar!.color as BotColor) : 6;
	return { shape, color };
}

/** A bot (or a channel member) as the v2 components want it, keeping its @handle. */
export type RosterBot = BotSummary & { handle: string };

export function rosterBot(b: Pick<HubBot, 'id' | 'handle' | 'name' | 'label' | 'avatar'>): RosterBot {
	return {
		id: b.id,
		handle: b.handle,
		name: b.name,
		...(b.label ? { label: b.label } : {}),
		look: lookOf(b.avatar),
		status: 'idle'
	};
}

export function memberBot(m: ChannelMember): RosterBot {
	return rosterBot({ id: m.bot_id, handle: m.handle, name: m.name, label: m.label, avatar: m.avatar });
}
