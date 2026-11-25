// Sidebar rows for channels: Channel (hub) -> ChannelSummary (ChannelListItem), pure so the Phase 1
// shell can reuse it. Members are lead first (the stacked avatar shows the lead on top), then in
// roster order; a member with a running task in this channel shows as "running".
import type { Channel } from '$lib/api/channels';
import { memberBot } from '$lib/api/channels';
import type { ChannelSummary } from '$lib/bots/types';
import { ms } from '$lib/util/time';

export interface ChannelRowOpts {
	/** unread count of a channel thread */
	unread?: (channelId: string) => number;
	/** bot ids with a running task in this channel */
	running?: (channelId: string) => Set<string> | string[];
	/** a fresher preview than the hub's last_preview (e.g. from live messages) */
	preview?: (channelId: string) => string | undefined;
}

export function channelRow(c: Channel, opts: ChannelRowOpts = {}): ChannelSummary {
	const busy = new Set(opts.running?.(c.id) ?? []);
	const members = [...c.members]
		.sort((a, b) => Number(b.bot_id === c.lead_bot_id || b.lead) - Number(a.bot_id === c.lead_bot_id || a.lead))
		.map((m) => ({ ...memberBot(m), status: busy.has(m.bot_id) ? ('running' as const) : ('idle' as const) }));
	const at = ms(c.updated_at);
	const unread = opts.unread?.(c.id) ?? 0;
	const preview = opts.preview?.(c.id) || c.last_preview;
	return {
		id: c.id,
		name: c.name,
		members,
		...(preview ? { preview } : {}),
		...(at ? { lastAt: new Date(at).toISOString() } : {}),
		...(unread > 0 ? { unread } : {})
	};
}

/** Every channel as a sidebar row, most recently active first. */
export function channelRows(list: Channel[], opts: ChannelRowOpts = {}): ChannelSummary[] {
	return [...list].sort((a, b) => ms(b.updated_at) - ms(a.updated_at)).map((c) => channelRow(c, opts));
}

/** Where a channel opens. */
export const channelHref = (id: string) => `/chat/channel/${encodeURIComponent(id)}`;
