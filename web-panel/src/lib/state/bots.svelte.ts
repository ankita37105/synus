// Bots (Phase 1): the user's named bots and their folders, the bot on screen, per-bot unread
// (rolled up from the chats' unread counts) and the live updates from bot_update /
// bot_folder_update / message events. Replaces the old app.agent singleton: the default bot is
// the user's first bot (the old agent profile), `current` is the bot whose chat is open.
import { api, type Bot, type BotFolder, type BotPatch, type CreateBotBody, type Message, type Thread } from '$lib/api';
import { unread } from './unread.svelte';
import { lookFromAvatar, isBotColor, isBotShape } from '$lib/bots/look';
import type { BotLook, BotSummary } from '$lib/bots/types';
import { ms } from '$lib/util/time';

/** a bot's look for BotAvatar (wire avatar -> palette index + shape) */
export function botLook(b: Pick<Bot, 'avatar' | 'id'> | null | undefined): BotLook {
	if (!b) return { shape: 'orb', color: 6 };
	const a = b.avatar;
	if (a && isBotShape(a.shape) && isBotColor(a.color)) return { shape: a.shape, color: a.color };
	return lookFromAvatar(a as never);
}

/** where a bot's URL lives */
export const botHref = (b: Pick<Bot, 'id'> | string) => `/b/${encodeURIComponent(typeof b === 'string' ? b : b.id)}`;
export const threadHref = (botId: string, threadId: string, dm = false) =>
	dm ? botHref(botId) : `${botHref(botId)}/t/${encodeURIComponent(threadId)}`;

class BotsState {
	list = $state<Bot[]>([]);
	folders = $state<BotFolder[]>([]);
	/** the bot whose chat is on screen (set by the /b/[bot] layout) */
	currentId = $state<string | null>(null);
	loaded = $state(false);
	/** hub without /api/bots (older hub): one synthetic bot made from the agent profile */
	unsupported = $state(false);
	/** last preview + time per bot (from threads and live messages) */
	private threadsRef: () => Thread[] = () => [];

	/** non-archived bots in sidebar order */
	active = $derived(
		this.list.filter((b) => !b.archived_at).sort((a, b) => a.sort - b.sort || a.created_at - b.created_at)
	);
	visible = $derived(this.active.filter((b) => !b.hidden));
	hidden = $derived(this.active.filter((b) => b.hidden));
	archived = $derived(this.list.filter((b) => !!b.archived_at));
	pinned = $derived(this.visible.filter((b) => b.pinned));
	default = $derived(this.list.find((b) => b.is_default) ?? this.active[0] ?? null);
	current = $derived(this.list.find((b) => b.id === this.currentId) ?? this.default);

	/** the bot shown when nothing else is: current, else default */
	get name(): string {
		return this.current?.name || 'Synus';
	}
	get defaultName(): string {
		return this.default?.name || 'Synus';
	}

	byId(id: string | null | undefined): Bot | undefined {
		return id ? this.list.find((b) => b.id === id) : undefined;
	}
	/** the bot a chat belongs to (pre-bot chats: the default bot) */
	botOf(t: Pick<Thread, 'bot_id'> | null | undefined): Bot | null {
		return this.byId(t?.bot_id) ?? this.default;
	}
	/** set by app.svelte.ts so the store can read the chat list without importing app */
	bindThreads(get: () => Thread[]) {
		this.threadsRef = get;
	}
	threadsOf(botId: string): Thread[] {
		const def = this.default?.id;
		return this.threadsRef()
			.filter((t) => (t.bot_id || def) === botId && t.kind !== 'routine' && t.kind !== 'channel') // channels are listed on their own
			.sort((a, b) => (a.kind === 'dm' ? -1 : b.kind === 'dm' ? 1 : ms(b.updated_at) - ms(a.updated_at)));
	}
	/** unread finished tasks across all chats of a bot */
	unreadOf(botId: string): number {
		return this.threadsOf(botId).reduce((n, t) => n + unread.count(t.id), 0);
	}
	/** newest chat of a bot (for the sidebar preview line and time) */
	latestOf(botId: string): Thread | undefined {
		return [...this.threadsOf(botId)].sort((a, b) => ms(b.updated_at) - ms(a.updated_at))[0];
	}
	summary(b: Bot, status: BotSummary['status'] = 'idle'): BotSummary {
		const last = this.latestOf(b.id);
		return {
			id: b.id,
			name: b.name,
			label: b.label || undefined,
			look: botLook(b),
			status,
			preview: plainPreview(last?.last_preview) || undefined,
			lastAt: last ? new Date(ms(last.updated_at)).toISOString() : undefined,
			unread: this.unreadOf(b.id),
			pinned: b.pinned,
			folderId: b.folder_id ?? undefined,
			model: b.model || undefined
		};
	}

	async load(): Promise<void> {
		try {
			const r = await api.bots();
			// archived bots loaded earlier (loadArchived) stay until restored
			this.list = [...r.bots, ...this.list.filter((b) => b.archived_at && !r.bots.some((x) => x.id === b.id))];
			this.folders = r.folders;
			this.unsupported = false;
		} catch (e) {
			const status = (e as { status?: number })?.status;
			if (status === 501 || status === 404) this.unsupported = true;
			else throw e;
		} finally {
			this.loaded = true;
		}
	}
	/** archived bots too (GET /api/bots?archived=1), merged into the list; quiet on an older hub */
	async loadArchived(): Promise<void> {
		if (this.unsupported) return;
		try {
			const r = await api.bots(true);
			for (const b of r.bots) if (b.archived_at) this.upsert(b);
		} catch {
			/* the archived list is optional */
		}
	}
	/** an older hub: a stand-in default bot from the agent profile so the shell still works */
	fallback(name: string, avatar: { shape: string; color: string } | null) {
		if (!this.unsupported) return;
		const look = lookFromAvatar(avatar as never);
		this.list = [
			{
				id: 'default', handle: 'default', name: name || 'Synus', label: '', instructions: '',
				avatar: { shape: look.shape, color: look.color }, folder_id: null, pinned: false, hidden: false, sort: 0,
				model: '', node_id: '', notify: true, is_default: true, dm_thread_id: null, memory_policy: 'shared+private',
				created_at: 0, updated_at: 0, archived_at: null
			}
		];
	}

	upsert(b: Bot) {
		if (!b?.id) return;
		const i = this.list.findIndex((x) => x.id === b.id);
		this.list = i >= 0 ? this.list.map((x, j) => (j === i ? { ...x, ...b } : x)) : [...this.list, b];
	}
	upsertFolder(f: BotFolder | { id: string; deleted: true }) {
		if (!f?.id) return;
		if ('deleted' in f && f.deleted) {
			this.folders = this.folders.filter((x) => x.id !== f.id);
			this.list = this.list.map((b) => (b.folder_id === f.id ? { ...b, folder_id: null } : b));
			return;
		}
		const ff = f as BotFolder;
		const i = this.folders.findIndex((x) => x.id === ff.id);
		this.folders = (i >= 0 ? this.folders.map((x, j) => (j === i ? { ...x, ...ff } : x)) : [...this.folders, ff]).sort(
			(a, b) => a.sort - b.sort
		);
	}
	/** live sync: bot_update / bot_folder_update */
	apply(kind: string, payload: unknown) {
		if (kind === 'bot_update') this.upsert(payload as Bot);
		else if (kind === 'bot_folder_update') this.upsertFolder(payload as BotFolder);
	}
	/** live message: nothing to store (previews come from the chat list), kept for the hook */
	noteMessage(_m: Message) {}

	async create(b: CreateBotBody): Promise<Bot> {
		const bot = await api.createBot(b);
		this.upsert(bot);
		return bot;
	}
	async patch(id: string, p: BotPatch): Promise<Bot> {
		const bot = await api.patchBot(id, p);
		this.upsert(bot);
		return bot;
	}
	async archive(id: string): Promise<void> {
		await api.archiveBot(id);
		const b = this.byId(id);
		if (b) this.upsert({ ...b, archived_at: Math.floor(Date.now() / 1000) });
	}
	/** make this bot the main one; the old main bot loses the flag locally right away */
	async makeMain(id: string): Promise<Bot> {
		const bot = await api.makeMainBot(id);
		this.list = this.list.map((x) => (x.id === bot.id ? { ...x, ...bot } : x.is_default ? { ...x, is_default: false } : x));
		return bot;
	}
	/** bring an archived bot back (PATCH archived:false) */
	async restore(id: string): Promise<Bot> {
		return this.patch(id, { archived: false });
	}
	/** put a bot into a project (null: out of any project); the main bot cannot join one */
	async moveToProject(id: string, projectId: string | null): Promise<Bot> {
		return this.patch(id, { project_id: projectId });
	}
	/** bots of one project (live, not hidden), in sidebar order */
	inProject(projectId: string): Bot[] {
		return this.visible.filter((b) => !b.is_default && b.project_id === projectId);
	}
	/** bots that sit in no (known) project and are not the main bot: the "Other bots" group */
	outsideProjects(projectIds: Set<string>): Bot[] {
		return this.visible.filter((b) => !b.is_default && !(b.project_id && projectIds.has(b.project_id)));
	}
	/** move a bot into a folder (null: out of any folder) */
	async moveToFolder(id: string, folderId: string | null): Promise<Bot> {
		return this.patch(id, { folder_id: folderId });
	}
	async renameFolder(id: string, name: string): Promise<BotFolder> {
		const f = await api.patchBotFolder(id, { name });
		this.upsertFolder(f);
		return f;
	}
	/** the bot's main chat (created on first call); returns the thread */
	async dm(id: string): Promise<Thread> {
		const r = await api.botDM(id);
		const b = this.byId(id);
		if (b && b.dm_thread_id !== r.thread.id) this.upsert({ ...b, dm_thread_id: r.thread.id });
		return r.thread;
	}
	async createFolder(name: string): Promise<BotFolder> {
		const f = await api.createBotFolder({ name });
		this.upsertFolder(f);
		return f;
	}
	async toggleFolder(f: BotFolder) {
		this.upsertFolder({ ...f, collapsed: !f.collapsed });
		try {
			this.upsertFolder(await api.patchBotFolder(f.id, { collapsed: !f.collapsed }));
		} catch {
			this.upsertFolder(f);
		}
	}
	async deleteFolder(id: string) {
		await api.deleteBotFolder(id);
		this.upsertFolder({ id, deleted: true });
	}

	reset() {
		this.list = [];
		this.folders = [];
		this.currentId = null;
		this.loaded = false;
		this.unsupported = false;
	}
}

export const bots = new BotsState();

/** a chat preview line without markdown marks ("**Your daily brief**" -> "Your daily brief") */
export function plainPreview(s: string | null | undefined): string {
	return (s ?? '')
		.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
		.replace(/[*`~]+|__/g, '')
		.replace(/^\s*(#{1,6}|>|[-•])\s+/gm, '')
		.replace(/\s+/g, ' ')
		.trim();
}
