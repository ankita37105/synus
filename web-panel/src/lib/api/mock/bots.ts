// Mock bots (Phase 1, docs/SYNUS-API.md "Bots"): many named bots per user, folders, each bot's
// main chat (DM) and its extra threads. The default bot is backfilled from the user's agent
// profile (S.agents) on first use and every pre-bot chat belongs to it, like the hub.
// GET/PUT /api/agent (auth.ts) stay a view over the default bot via syncDefaultFromAgent().
import { S, save, rid, emit, json, fail, strip, mine, node, type Owned } from './state';
import { route } from './router';
import { nearestColor } from '$lib/bots/look';
import type { Bot, BotAvatarShape, BotFolder, Message, Thread } from '../types';

const SHAPES: BotAvatarShape[] = ['orb', 'square', 'blob', 'spark', 'diamond', 'hex', 'petal', 'ring'];
const MAX_BOTS = 200;
const MAX_FOLDERS = 50;
const now = () => Math.floor(Date.now() / 1000);

function slug(name: string): string {
	return name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'bot';
}
function uniqueHandle(uid: string, name: string, self?: string): string {
	const base = slug(name);
	const taken = new Set(mine(S.bots, uid).filter((b) => b.id !== self).map((b) => b.handle));
	let h = base;
	for (let i = 2; taken.has(h); i++) h = `${base}-${i}`;
	return h;
}

/** The user's default bot, created from the agent profile (or "Synus") when missing. */
export function defaultBot(uid: string): Owned<Bot> {
	const have = S.bots.find((b) => b.user_id === uid && b.is_default);
	if (have) return have;
	const prof = S.agents[uid];
	const legacy = prof?.avatar?.color && String(prof.avatar.color).startsWith('#') ? String(prof.avatar.color) : '';
	const t = now();
	const b: Owned<Bot> = {
		id: rid('bot'),
		user_id: uid,
		handle: '',
		name: prof?.name || 'Synus',
		label: '',
		instructions: '',
		avatar: {
			shape: SHAPES.includes(prof?.avatar?.shape as BotAvatarShape) ? (prof!.avatar.shape as BotAvatarShape) : 'orb',
			color: legacy ? nearestColor(legacy) : 6,
			...(legacy ? { legacy_color: legacy } : {})
		},
		folder_id: null,
		project_id: null,
		pinned: false,
		hidden: false,
		sort: 0,
		model: '',
		node_id: '',
		notify: true,
		is_default: true,
		dm_thread_id: null,
		memory_policy: 'shared+private',
		created_at: t,
		updated_at: t,
		archived_at: null
	};
	b.handle = uniqueHandle(uid, b.name, b.id);
	S.bots.push(b);
	save();
	return b;
}

/** PUT /api/agent: the old profile edits the default bot's name and look. */
export function syncDefaultFromAgent(uid: string) {
	const b = defaultBot(uid);
	const prof = S.agents[uid];
	if (!prof) return;
	b.name = prof.name || b.name;
	if (prof.avatar?.shape && SHAPES.includes(prof.avatar.shape as BotAvatarShape)) b.avatar.shape = prof.avatar.shape as BotAvatarShape;
	if (prof.avatar?.color && String(prof.avatar.color).startsWith('#')) {
		b.avatar.color = nearestColor(String(prof.avatar.color));
		b.avatar.legacy_color = String(prof.avatar.color);
	}
	b.updated_at = now();
	save();
	emit(uid, 'bot_update', strip(b));
}

/** the bot a thread belongs to (pre-bot chats: the default bot) */
export function threadBotId(uid: string, t: Thread): string {
	return t.bot_id || defaultBot(uid).id;
}

const authorKind = (m: Message): Message['author_kind'] =>
	m.author_kind ?? (m.role === 'user' ? 'user' : m.role === 'system' ? 'system' : 'bot');

/** a thread as the hub reports it: bot resolved, kind "" -> topic, one-line preview */
export function threadOut(uid: string, t: Owned<Thread>): Thread {
	const last = [...S.messages].reverse().find((m) => m.thread_id === t.id && m.content.trim());
	const p = (last?.content ?? '').split(/\s+/).join(' ').trim();
	return {
		...strip(t),
		bot_id: threadBotId(uid, t),
		kind: t.kind || 'topic',
		last_preview: p.length > 140 ? p.slice(0, 139) + '…' : p
	};
}
export function messageOut(m: Owned<Message>): Message {
	const out = strip(m) as Message;
	return { ...out, author_kind: authorKind(out) };
}

/** 400 errors for a create / patch body, or null */
function invalid(uid: string, body: Record<string, any>, create: boolean): Response | null {
	if (create || body.name !== undefined) {
		const n = String(body.name ?? '').trim();
		if (!n || n.length > 40) return fail(400, 'invalid_name', 'Give the bot a name (up to 40 characters).');
	}
	if (body.label !== undefined && String(body.label).length > 24) return fail(400, 'invalid_label', 'Keep the label to 24 characters.');
	if (body.instructions !== undefined && String(body.instructions).length > 8000)
		return fail(400, 'invalid_instructions', 'Instructions can be up to 8000 characters.');
	if (body.avatar !== undefined) {
		const a = body.avatar ?? {};
		if (!SHAPES.includes(a.shape) || !Number.isInteger(a.color) || a.color < 1 || a.color > 10)
			return fail(400, 'invalid_avatar', 'Pick a shape and a colour.');
	}
	if (body.model !== undefined && String(body.model).length > 200) return fail(400, 'invalid_model', 'Model name too long.');
	if (body.node_id !== undefined && body.node_id && body.node_id !== 'cloud' && !node(uid, String(body.node_id)))
		return fail(400, 'invalid_node_id', 'That server does not exist.');
	if (body.folder_id !== undefined && body.folder_id && !S.botFolders.some((f) => f.user_id === uid && f.id === body.folder_id))
		return fail(400, 'invalid_folder_id', 'That folder does not exist.');
	if (body.project_id && !S.projects.some((p) => p.user_id === uid && p.id === body.project_id))
		return fail(400, 'invalid_project_id', 'That project does not exist.');
	if (body.memory_policy !== undefined && !['shared+private', 'private'].includes(body.memory_policy))
		return fail(400, 'invalid_memory_policy', 'Unknown memory setting.');
	return null;
}

function sorted(list: Owned<Bot>[]): Owned<Bot>[] {
	return [...list].sort((a, b) => a.sort - b.sort || a.created_at - b.created_at || (a.id < b.id ? -1 : 1));
}
const folderList = (uid: string) => mine(S.botFolders, uid).sort((a, b) => a.sort - b.sort).map(strip);

function ownBot(uid: string, id: string) {
	defaultBot(uid);
	return S.bots.find((b) => b.user_id === uid && b.id === id);
}

/** The folder of this name (case-insensitive) or a new one; used by pack installs. `created` says which. */
export function ensureFolder(uid: string, name: string): { folder: Owned<BotFolder>; created: boolean } {
	const have = S.botFolders.find((f) => f.user_id === uid && f.name.toLowerCase() === name.toLowerCase());
	if (have) return { folder: have, created: false };
	const f: Owned<BotFolder> = { id: rid('fld'), user_id: uid, name, sort: mine(S.botFolders, uid).length, collapsed: false };
	S.botFolders.push(f);
	save();
	emit(uid, 'bot_folder_update', strip(f));
	return { folder: f, created: true };
}

/** A bot made by a template or pack install (the same fields POST /api/bots fills). */
export function addInstalledBot(
	uid: string,
	p: { name: string; label?: string; instructions: string; avatar: { shape: BotAvatarShape; color: number }; folder_id?: string }
): Owned<Bot> {
	defaultBot(uid);
	const t = now();
	const b: Owned<Bot> = {
		id: rid('bot'),
		user_id: uid,
		handle: uniqueHandle(uid, p.name),
		name: p.name,
		label: p.label ?? '',
		instructions: p.instructions,
		avatar: p.avatar,
		folder_id: p.folder_id || null,
		project_id: null,
		pinned: false,
		hidden: false,
		sort: Math.max(0, ...mine(S.bots, uid).map((x) => x.sort)) + 1,
		model: '',
		node_id: '',
		notify: true,
		is_default: false,
		dm_thread_id: null,
		memory_policy: 'shared+private',
		created_at: t,
		updated_at: t,
		archived_at: null
	};
	S.bots.push(b);
	save();
	emit(uid, 'bot_update', strip(b));
	return b;
}

/** /api/bots, /api/bots/{id}, /api/bots/{id}/dm, /api/bots/{id}/threads, /api/bot-folders */
export function registerBotRoutes() {
	route('GET', '/api/bots', true, ({ uid, q }) => {
		defaultBot(uid);
		const all = q.get('archived') === '1';
		const bots = sorted(mine(S.bots, uid).filter((b) => all || !b.archived_at)).map(strip);
		return json(200, { bots, folders: folderList(uid) });
	});
	route('POST', '/api/bots', true, ({ uid, body }) => {
		defaultBot(uid);
		const bad = invalid(uid, body, true);
		if (bad) return bad;
		if (mine(S.bots, uid).filter((b) => !b.archived_at).length >= MAX_BOTS) return fail(409, 'too_many_bots', 'You have the most bots allowed (200).');
		const t = now();
		const name = String(body.name).trim();
		const b: Owned<Bot> = {
			id: rid('bot'),
			user_id: uid,
			handle: uniqueHandle(uid, name),
			name,
			label: String(body.label ?? '').trim(),
			instructions: String(body.instructions ?? ''),
			avatar: body.avatar ? { shape: body.avatar.shape, color: body.avatar.color } : { shape: 'orb', color: 1 + (mine(S.bots, uid).length % 10) },
			folder_id: body.folder_id || null,
			project_id: body.project_id || null,
			pinned: !!body.pinned,
			hidden: false,
			sort: Math.max(0, ...mine(S.bots, uid).map((x) => x.sort)) + 1,
			model: String(body.model ?? ''),
			node_id: String(body.node_id ?? ''),
			notify: body.notify !== false,
			is_default: false,
			dm_thread_id: null,
			memory_policy: body.memory_policy ?? 'shared+private',
			created_at: t,
			updated_at: t,
			archived_at: null
		};
		S.bots.push(b);
		save();
		emit(uid, 'bot_update', strip(b));
		return json(201, { bot: strip(b) });
	});
	route('GET', '/api/bots/([^/]+)', true, ({ uid, m }) => {
		const b = ownBot(uid, m[1]!);
		return b ? json(200, { bot: strip(b) }) : fail(404, 'not_found', 'Bot not found.');
	});
	route('PATCH', '/api/bots/([^/]+)', true, ({ uid, m, body }) => {
		const b = ownBot(uid, m[1]!);
		if (!b) return fail(404, 'not_found', 'Bot not found.');
		const bad = invalid(uid, body, false);
		if (bad) return bad;
		if (body.name !== undefined) {
			b.name = String(body.name).trim();
			b.handle = uniqueHandle(uid, b.name, b.id);
		}
		if (body.label !== undefined) b.label = String(body.label).trim();
		if (body.instructions !== undefined) b.instructions = String(body.instructions);
		if (body.avatar !== undefined) b.avatar = { shape: body.avatar.shape, color: body.avatar.color };
		if (body.folder_id !== undefined) b.folder_id = body.folder_id || null;
		if (body.project_id !== undefined) {
			if (body.project_id && b.is_default) return fail(409, 'default_bot', 'The main bot cannot belong to a project.');
			b.project_id = body.project_id || null;
		}
		for (const k of ['pinned', 'hidden', 'notify'] as const) if (body[k] !== undefined) b[k] = !!body[k];
		if (body.sort !== undefined) b.sort = Number(body.sort) || 0;
		if (body.model !== undefined) b.model = String(body.model);
		if (body.node_id !== undefined) b.node_id = String(body.node_id ?? '');
		if (body.memory_policy !== undefined) b.memory_policy = body.memory_policy;
		if (body.archived === false) b.archived_at = null;
		if (body.archived === true && !b.archived_at) {
			const r = archiveRule(uid, b);
			if (r) return r;
			b.archived_at = now();
		}
		b.updated_at = now();
		// the old profile view follows the default bot
		if (b.is_default && (body.name !== undefined || body.avatar !== undefined)) {
			const prev = S.agents[uid];
			S.agents[uid] = { name: b.name, avatar: { shape: (['orb', 'square', 'blob', 'spark'].includes(b.avatar.shape) ? b.avatar.shape : 'orb') as 'orb', color: prev?.avatar?.color ?? '#2f7bff' } };
		}
		save();
		emit(uid, 'bot_update', strip(b));
		return json(200, { bot: strip(b) });
	});
	route('DELETE', '/api/bots/([^/]+)', true, ({ uid, m }) => {
		const b = ownBot(uid, m[1]!);
		if (!b) return fail(404, 'not_found', 'Bot not found.');
		if (b.archived_at) return json(204);
		const r = archiveRule(uid, b);
		if (r) return r;
		b.archived_at = now();
		b.updated_at = now();
		save();
		emit(uid, 'bot_update', strip(b));
		return json(204);
	});
	route('PUT', '/api/bots/([^/]+)/default', true, ({ uid, m }) => {
		const b = ownBot(uid, m[1]!);
		if (!b) return fail(404, 'not_found', 'Bot not found.');
		if (b.archived_at) return fail(409, 'bot_archived', 'An archived bot can’t be the main bot.');
		if (b.is_default) return json(200, { bot: strip(b) });
		const old = defaultBot(uid);
		// chats without a bot_id belonged to the old main bot: keep them there
		for (const t of mine(S.threads, uid)) if (!t.bot_id) t.bot_id = old.id;
		old.is_default = false;
		old.updated_at = now();
		b.is_default = true;
		b.project_id = null;
		b.updated_at = now();
		S.agents[uid] = {
			name: b.name,
			avatar: { shape: (['orb', 'square', 'blob', 'spark'].includes(b.avatar.shape) ? b.avatar.shape : 'orb') as 'orb', color: S.agents[uid]?.avatar?.color ?? '#2f7bff' }
		};
		save();
		emit(uid, 'bot_update', strip(old));
		emit(uid, 'bot_update', strip(b));
		return json(200, { bot: strip(b) });
	});
	route('POST', '/api/bots/([^/]+)/dm', true, ({ uid, m }) => {
		const b = ownBot(uid, m[1]!);
		if (!b) return fail(404, 'not_found', 'Bot not found.');
		const have = b.dm_thread_id ? S.threads.find((t) => t.id === b.dm_thread_id && t.user_id === uid) : undefined;
		if (have) return json(200, { thread: threadOut(uid, have), created: false });
		if (b.archived_at) return fail(409, 'bot_archived', 'This bot is archived. Restore it first.');
		const t0 = Date.now();
		const t: Owned<Thread> = {
			id: rid('thr'), user_id: uid, title: b.name, node_id: b.node_id && b.node_id !== 'cloud' ? b.node_id : null,
			project_id: null, created_at: t0, updated_at: t0, bot_id: b.id, kind: 'dm'
		};
		S.threads.push(t);
		b.dm_thread_id = t.id;
		b.updated_at = now();
		save();
		emit(uid, 'bot_update', strip(b));
		return json(200, { thread: threadOut(uid, t), created: true });
	});
	route('GET', '/api/bots/([^/]+)/threads', true, ({ uid, m }) => {
		const b = ownBot(uid, m[1]!);
		if (!b) return fail(404, 'not_found', 'Bot not found.');
		return json(200, { threads: botThreads(uid, b.id) });
	});

	route('GET', '/api/bot-folders', true, ({ uid }) => json(200, { folders: folderList(uid) }));
	route('POST', '/api/bot-folders', true, ({ uid, body }) => {
		const name = String(body.name ?? '').trim();
		if (!name || name.length > 40) return fail(400, 'invalid_name', 'Give the folder a name (up to 40 characters).');
		if (mine(S.botFolders, uid).length >= MAX_FOLDERS) return fail(409, 'too_many_folders', 'You have the most folders allowed (50).');
		const f: Owned<BotFolder> = {
			id: rid('fld'), user_id: uid, name,
			sort: typeof body.sort === 'number' ? body.sort : mine(S.botFolders, uid).length,
			collapsed: !!body.collapsed
		};
		S.botFolders.push(f);
		save();
		emit(uid, 'bot_folder_update', strip(f));
		return json(201, { folder: strip(f) });
	});
	route('PATCH', '/api/bot-folders/([^/]+)', true, ({ uid, m, body }) => {
		const f = S.botFolders.find((x) => x.user_id === uid && x.id === m[1]);
		if (!f) return fail(404, 'not_found', 'Folder not found.');
		if (body.name !== undefined) {
			const name = String(body.name).trim();
			if (!name || name.length > 40) return fail(400, 'invalid_name', 'Give the folder a name (up to 40 characters).');
			f.name = name;
		}
		if (body.sort !== undefined) f.sort = Number(body.sort) || 0;
		if (body.collapsed !== undefined) f.collapsed = !!body.collapsed;
		save();
		emit(uid, 'bot_folder_update', strip(f));
		return json(200, { folder: strip(f) });
	});
	route('DELETE', '/api/bot-folders/([^/]+)', true, ({ uid, m }) => {
		const f = S.botFolders.find((x) => x.user_id === uid && x.id === m[1]);
		if (!f) return json(204);
		S.botFolders = S.botFolders.filter((x) => x !== f);
		for (const b of mine(S.bots, uid))
			if (b.folder_id === f.id) {
				b.folder_id = null;
				b.updated_at = now();
				emit(uid, 'bot_update', strip(b));
			}
		save();
		emit(uid, 'bot_folder_update', { id: f.id, deleted: true });
		return json(204);
	});
}

/** 409 default_bot / last_bot, or null when the bot may be archived */
function archiveRule(uid: string, b: Owned<Bot>): Response | null {
	if (b.is_default) return fail(409, 'default_bot', 'The default bot can’t be archived.');
	if (mine(S.bots, uid).filter((x) => !x.archived_at).length <= 1) return fail(409, 'last_bot', 'You need at least one bot.');
	return null;
}

/** DM first, then topics newest first; routine threads excluded */
export function botThreads(uid: string, botId: string): Thread[] {
	const list = mine(S.threads, uid)
		.filter((t) => threadBotId(uid, t) === botId && t.kind !== 'routine')
		.map((t) => threadOut(uid, t));
	return list.sort((a, b) => (a.kind === 'dm' ? -1 : b.kind === 'dm' ? 1 : Number(b.updated_at) - Number(a.updated_at)));
}
