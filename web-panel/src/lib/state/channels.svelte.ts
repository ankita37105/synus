// Channels and the bot directory for the Phase 3 screens (sidebar Channels group, channel page,
// system lines). Small on purpose: the Phase 1 shell may fold this into its own bots store.
import { channelsApi, rosterBot, type Channel, type RosterBot } from '$lib/api/channels';
import type { BotLook } from '$lib/bots/types';

class BotDirectory {
	/** live bots (pickers) */
	list = $state<RosterBot[]>([]);
	/** every bot incl. archived, for names in old messages and lines */
	everyone = $state<RosterBot[]>([]);
	loaded = $state(false);
	private pending: Promise<void> | null = null;

	load(force = false): Promise<void> {
		if (this.loaded && !force) return Promise.resolve();
		if (this.pending) return this.pending;
		this.pending = channelsApi
			.bots()
			.then((bots) => {
				this.everyone = bots.map(rosterBot);
				this.list = bots.filter((b) => !b.archived_at).map(rosterBot);
				this.loaded = true;
			})
			.catch(() => {
				/* the hub may not serve /api/bots yet: lines fall back to "a bot" */
			})
			.finally(() => {
				this.pending = null;
			});
		return this.pending;
	}

	byId(id: string): RosterBot | undefined {
		return this.list.find((b) => b.id === id) ?? this.everyone.find((b) => b.id === id);
	}

	/** name + look for a system line chip; unknown ids still render */
	chip(id: string): { name: string; look: BotLook } {
		const b = this.byId(id);
		return b ? { name: b.name, look: b.look } : { name: 'a bot', look: { shape: 'orb', color: 10 } };
	}
}
export const botDirectory = new BotDirectory();

class ChannelStore {
	list = $state<Channel[]>([]);
	loaded = $state(false);

	async load(): Promise<void> {
		try {
			this.list = await channelsApi.list();
			this.loaded = true;
		} catch {
			/* no channels endpoint: the group stays hidden */
		}
	}

	get(id: string): Channel | undefined {
		return this.list.find((c) => c.id === id);
	}

	upsert(c: Channel) {
		const i = this.list.findIndex((x) => x.id === c.id);
		this.list = i < 0 ? [c, ...this.list] : this.list.map((x) => (x.id === c.id ? c : x));
	}

	remove(id: string) {
		this.list = this.list.filter((c) => c.id !== id);
	}
}
export const channels = new ChannelStore();
