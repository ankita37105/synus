// Mock channels and bot-to-bot messages (docs/specs/PHASE3-BOT-MESSAGING.md sections 2, 3 and 6).
//
// - Channels CRUD: a channel is a thread with kind "channel" (thread.bot_id = the lead) plus a
//   member roster (max 6 -> 409 channel_full). Adding, removing and changing the lead post
//   joined / left / lead system lines.
// - A message in a channel goes to the @mentioned members (one task each) or, with no mention, to
//   the lead. Each bot answers with an assistant message carrying author_bot_id.
// - Bot-to-bot handoff in an ordinary chat (the default bot): "ask @eng …" posts a messaged line,
//   the reply as a message_from line, an exchange line and the default bot's answer. "ping-pong
//   with @eng" makes the two bots bounce until the pair-rate guard stops them (a guard line).
// - GET /api/bot-links/{id}/exchange lists every link of that exchange.
//
// threads.ts hands a send to channelSend() first; everything else is registered here.
import { S, save, rid, emit, json, fail, strip, sleep, mine, type Owned } from './state';
import { route } from './router';
import { botById, botByHandle, botsOf, defaultBot } from './botRoster';
import type { BotLinkRow, Channel, ChannelMember, HubBot } from '../channels';
import type { Message, Task, Thread } from '../types';

const KEY = 'synus.mock.channels';
const CAP = 6;

interface MemberRow {
	bot_id: string;
	lead: boolean;
	joined_at: number;
}
interface LinkRow extends BotLinkRow {
	user_id: string;
	root: string;
}
interface Store {
	members: Record<string, MemberRow[]>;
	links: LinkRow[];
}
function load(): Store {
	try {
		const raw = globalThis.localStorage?.getItem(KEY);
		const v = raw ? JSON.parse(raw) : null;
		if (v && typeof v === 'object') return { members: v.members ?? {}, links: v.links ?? [] };
	} catch {
		/* fresh */
	}
	return { members: {}, links: [] };
}
const C: Store = load();
function persist() {
	try {
		globalThis.localStorage?.setItem(KEY, JSON.stringify(C));
	} catch {
		/* ignore */
	}
}

const isChannel = (t: Thread | undefined) => t?.kind === 'channel';
const channelThread = (uid: string, id: string) =>
	S.threads.find((t) => t.id === id && t.user_id === uid && t.kind === 'channel');

function memberView(uid: string, r: MemberRow): ChannelMember | null {
	const b = botById(uid, r.bot_id);
	if (!b) return null;
	return { bot_id: b.id, handle: b.handle, name: b.name, label: b.label ?? '', avatar: b.avatar ?? null, lead: r.lead, joined_at: r.joined_at };
}

function view(uid: string, t: Owned<Thread>): Channel {
	const rows = C.members[t.id] ?? [];
	const last = [...S.messages].reverse().find((m) => m.thread_id === t.id && m.role !== 'system');
	return {
		id: t.id,
		name: t.title,
		lead_bot_id: rows.find((r) => r.lead)?.bot_id ?? null,
		last_preview: last?.content.slice(0, 120) ?? '',
		updated_at: t.updated_at,
		created_at: t.created_at,
		members: rows.map((r) => memberView(uid, r)).filter((m): m is ChannelMember => !!m)
	};
}

/** a system line (role system, author system, meta JSON string like the hub) */
function systemLine(uid: string, threadId: string, content: string, meta: Record<string, unknown>, taskId?: string) {
	const msg: Owned<Message> = {
		id: rid('msg'), user_id: uid, thread_id: threadId, role: 'system', content, author_kind: 'system',
		meta: JSON.stringify(meta), created_at: Date.now(), ...(taskId ? { task_id: taskId } : {})
	};
	S.messages.push(msg);
	save();
	emit(uid, 'message', strip(msg), threadId);
	return msg;
}

function botReply(uid: string, threadId: string, bot: HubBot, content: string, taskId: string) {
	const msg: Owned<Message> = {
		id: rid('msg'), user_id: uid, thread_id: threadId, role: 'assistant', content, author_kind: 'bot',
		author_bot_id: bot.id, task_id: taskId, created_at: Date.now()
	};
	S.messages.push(msg);
	const t = S.threads.find((x) => x.id === threadId);
	if (t) t.updated_at = Date.now();
	save();
	emit(uid, 'message', strip(msg), threadId);
}

function newTask(uid: string, threadId: string, title: string, botId: string, mode: string): Owned<Task> {
	const task: Owned<Task> & { bot_id?: string } = {
		id: rid('tsk'), user_id: uid, thread_id: threadId, node_id: 'cloud', title: title.slice(0, 80),
		status: 'running', mode: (mode as Task['mode']) || 'fast', model: 'mock-model', started_at: Date.now(),
		finished_at: null, steps_done: 0, bot_id: botId
	};
	S.tasks.push(task);
	return task;
}
function finish(uid: string, task: Owned<Task>) {
	task.status = 'done';
	task.finished_at = Date.now();
	save();
	emit(uid, 'task_update', strip(task), task.thread_id);
}

function addLink(uid: string, l: Omit<LinkRow, 'user_id' | 'created_at' | 'id'> & { id?: string }): LinkRow {
	const row: LinkRow = { id: l.id ?? rid('lnk'), user_id: uid, created_at: Date.now(), ...l } as LinkRow;
	C.links.push(row);
	persist();
	return row;
}

const preview = (s: string, n = 140) => (s.length > n ? s.slice(0, n - 1) + '…' : s);

/** @handles in the text that are members of the channel, in order, unique, max 6 */
export function mentionedMembers(uid: string, threadId: string, content: string): HubBot[] {
	const rows = C.members[threadId] ?? [];
	const out: HubBot[] = [];
	for (const m of content.matchAll(/(^|[\s([{"'])@([A-Za-z0-9_.-]+)/g)) {
		const h = m[2]!.replace(/[.,]+$/, '');
		const b = botByHandle(uid, h);
		if (b && rows.some((r) => r.bot_id === b.id)) {
			if (!out.some((x) => x.id === b.id)) out.push(b);
		} else if (/^(everyone|all)$/i.test(h)) {
			// @everyone / @all: every member, lead first (the hub's addressedBots)
			for (const r of [...rows].sort((x, y) => Number(!!y.lead) - Number(!!x.lead))) {
				const mb = botById(uid, r.bot_id);
				if (mb && !out.some((x) => x.id === mb.id) && out.length < CAP) out.push(mb);
			}
		}
		if (out.length >= CAP) break;
	}
	return out;
}

/**
 * A send that the channel mock answers itself (a channel message, a bot handoff, a ping-pong),
 * or null to let threads.ts run it as usual.
 */
export function channelSend(uid: string, t: Owned<Thread>, content: string, body: Record<string, any>): Response | null {
	if (isChannel(t)) return sendToChannel(uid, t, content, body);
	const def = defaultBot(uid);
	const ping = /\bping[- ]?pong\b[^@]*@([A-Za-z0-9_-]+)/i.exec(content);
	const ask = /\b(?:ask|message|tell)\s+@([A-Za-z0-9_-]+)/i.exec(content);
	const target = ping ?? ask;
	if (!target) return null;
	const to = botByHandle(uid, target[1]!);
	if (!to || to.id === def.id) return null;
	const busy = S.tasks.find((x) => x.thread_id === t.id && ['running', 'waiting', 'queued'].includes(x.status));
	if (busy) return null;
	return ping ? pingPong(uid, t, content, def, to, body) : handoff(uid, t, content, def, to, body);
}

function userMessage(uid: string, t: Owned<Thread>, content: string, taskId: string) {
	if (t.title === 'New chat') t.title = content.slice(0, 48);
	t.updated_at = Date.now();
	const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, author_kind: 'user', task_id: taskId, created_at: Date.now() };
	S.messages.push(msg);
	return msg;
}

function handoff(uid: string, t: Owned<Thread>, content: string, def: HubBot, to: HubBot, body: Record<string, any>): Response {
	const task = newTask(uid, t.id, content, def.id, body.mode);
	const msg = userMessage(uid, t, content, task.id);
	save();
	emit(uid, 'message', strip(msg), t.id);
	emit(uid, 'task_update', strip(task), t.id);
	const question = content.replace(/^.*?\b(?:ask|message|tell)\s+@[A-Za-z0-9_-]+\s*/i, '').trim() || content;
	const answer = `Here is what I found about "${preview(question, 60)}": the build passes and the API is ready.`;
	void (async () => {
		await sleep(250);
		const out = addLink(uid, { from_bot_id: def.id, to_bot_id: to.id, kind: 'message', text: question, status: 'delivered', root: '' });
		out.root = out.id;
		persist();
		systemLine(uid, t.id, `Messaged @${to.handle}`, { line: 'messaged', bots: [to.id], link_id: out.id, text: preview(question) }, task.id);
		await sleep(450);
		out.status = 'answered';
		const back = addLink(uid, { from_bot_id: to.id, to_bot_id: def.id, kind: 'reply', text: answer, status: 'delivered', root: out.id });
		persist();
		systemLine(uid, t.id, `Message from @${to.handle}`, { line: 'message_from', bots: [to.id], link_id: back.id, text: preview(answer) }, task.id);
		await sleep(150);
		systemLine(uid, t.id, `2 messages with @${to.handle}`, { line: 'exchange', bots: [def.id, to.id], link_id: out.id, count: 2 }, task.id);
		await sleep(150);
		botReply(uid, t.id, def, `I asked @${to.handle}. ${to.name} says: ${answer}`, task.id);
		finish(uid, task);
	})();
	return json(202, { message: strip(msg), task: strip(task) });
}

function pingPong(uid: string, t: Owned<Thread>, content: string, def: HubBot, to: HubBot, body: Record<string, any>): Response {
	const task = newTask(uid, t.id, content, def.id, body.mode);
	const msg = userMessage(uid, t, content, task.id);
	save();
	emit(uid, 'message', strip(msg), t.id);
	emit(uid, 'task_update', strip(task), t.id);
	void (async () => {
		await sleep(250);
		let root = '';
		// the pair rate allows 6 links per bot pair in 10 minutes: the 7th is refused
		for (let i = 0; i < 6; i++) {
			const fromDef = i % 2 === 0;
			const l = addLink(uid, {
				from_bot_id: fromDef ? def.id : to.id, to_bot_id: fromDef ? to.id : def.id, kind: i === 0 ? 'message' : 'reply',
				text: fromDef ? 'Ping' : 'Pong', status: 'answered', root
			});
			if (!root) {
				root = l.id;
				l.root = l.id;
				persist();
			}
		}
		systemLine(uid, t.id, `Messaged @${to.handle}`, { line: 'messaged', bots: [to.id], link_id: root, text: 'Ping' }, task.id);
		await sleep(200);
		systemLine(uid, t.id, `6 messages with @${to.handle}`, { line: 'exchange', bots: [def.id, to.id], link_id: root, count: 6 }, task.id);
		await sleep(150);
		addLink(uid, { from_bot_id: def.id, to_bot_id: to.id, kind: 'reply', text: 'Ping', status: 'blocked', root });
		const text = 'Stopped: these bots messaged each other 6 times in 10 minutes';
		systemLine(uid, t.id, text, { line: 'guard', bots: [def.id, to.id], code: 'pair_rate', text }, task.id);
		await sleep(150);
		botReply(uid, t.id, def, `@${to.handle} and I went back and forth too often, so Synus paused us. Tell me how to continue.`, task.id);
		finish(uid, task);
	})();
	return json(202, { message: strip(msg), task: strip(task) });
}

function sendToChannel(uid: string, t: Owned<Thread>, content: string, body: Record<string, any>): Response {
	const rows = C.members[t.id] ?? [];
	if (!rows.length) return fail(409, 'channel_empty', 'Add a bot to this channel first.');
	let to = mentionedMembers(uid, t.id, content);
	if (!to.length) {
		const lead = botById(uid, rows.find((r) => r.lead)?.bot_id ?? rows[0]!.bot_id);
		if (lead) to = [lead];
	}
	t.updated_at = Date.now();
	const tasks = to.map((b) => newTask(uid, t.id, content, b.id, body.mode));
	const msg: Owned<Message> = {
		id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, author_kind: 'user', task_id: tasks[0]?.id, created_at: Date.now()
	};
	S.messages.push(msg);
	save();
	emit(uid, 'message', strip(msg), t.id);
	for (const k of tasks) emit(uid, 'task_update', strip(k), t.id);
	void (async () => {
		for (let i = 0; i < to.length; i++) {
			await sleep(300 + i * 150);
			const b = to[i]!;
			botReply(uid, t.id, b, `${b.name} here. On "${preview(content.replace(/@[A-Za-z0-9_-]+\s*/g, '').trim() || content, 60)}": on it.`, tasks[i]!.id);
			finish(uid, tasks[i]!);
		}
	})();
	return json(202, { message: strip(msg), task: tasks[0] ? strip(tasks[0]) : null, tasks: tasks.map(strip) });
}

function lead(uid: string, threadId: string, botId: string) {
	const rows = C.members[threadId] ?? [];
	for (const r of rows) r.lead = r.bot_id === botId;
	const t = S.threads.find((x) => x.id === threadId && x.user_id === uid);
	if (t) t.bot_id = botId;
}

/** /api/channels*, /api/bot-links/{id}/exchange */
export function registerChannelRoutes() {
	route('GET', '/api/channels', true, ({ uid }) =>
		json(200, {
			channels: mine(S.threads, uid)
				.filter(isChannel)
				.sort((a, b) => Number(b.updated_at) - Number(a.updated_at))
				.map((t) => view(uid, t))
		})
	);
	route('POST', '/api/channels', true, ({ uid, body }) => {
		const ids: string[] = Array.isArray(body.bot_ids) ? [...new Set(body.bot_ids.map(String))] as string[] : [];
		if (!ids.length) return fail(400, 'invalid_request', 'Pick at least one bot.');
		if (ids.length > CAP) return fail(409, 'channel_full', `A channel holds up to ${CAP} bots.`);
		const bots = ids.map((id) => botById(uid, id));
		if (bots.some((b) => !b)) return fail(400, 'bot_not_found', 'One of those bots no longer exists.');
		const leadId = body.lead_bot_id && ids.includes(String(body.lead_bot_id)) ? String(body.lead_bot_id) : ids[0]!;
		const name = String(body.name ?? '').trim().slice(0, 60) || bots.map((b) => b!.name).join(', ').slice(0, 60);
		const now = Date.now();
		const t: Owned<Thread> = { id: rid('thr'), user_id: uid, title: name, kind: 'channel', bot_id: leadId, node_id: null, project_id: null, created_at: now, updated_at: now };
		S.threads.push(t);
		C.members[t.id] = ids.map((id) => ({ bot_id: id, lead: id === leadId, joined_at: now }));
		persist();
		save();
		return json(201, { channel: view(uid, t) });
	});
	route('GET', '/api/channels/([^/]+)', true, ({ uid, m }) => {
		const t = channelThread(uid, m[1]!);
		return t ? json(200, { channel: view(uid, t) }) : fail(404, 'not_found', 'Channel not found.');
	});
	route('PATCH', '/api/channels/([^/]+)', true, ({ uid, m, body }) => {
		const t = channelThread(uid, m[1]!);
		if (!t) return fail(404, 'not_found', 'Channel not found.');
		const name = String(body.name ?? '').trim().slice(0, 60);
		if (!name) return fail(400, 'invalid_request', 'Give the channel a name.');
		t.title = name;
		t.updated_at = Date.now();
		save();
		return json(200, { channel: view(uid, t) });
	});
	route('POST', '/api/channels/([^/]+)/members', true, ({ uid, m, body }) => {
		const t = channelThread(uid, m[1]!);
		if (!t) return fail(404, 'not_found', 'Channel not found.');
		const b = botById(uid, String(body.bot_id ?? ''));
		if (!b) return fail(400, 'bot_not_found', 'That bot no longer exists.');
		const rows = (C.members[t.id] ??= []);
		if (rows.some((r) => r.bot_id === b.id)) return json(200, { channel: view(uid, t) });
		if (rows.length >= CAP) return fail(409, 'channel_full', `A channel holds up to ${CAP} bots.`);
		rows.push({ bot_id: b.id, lead: rows.length === 0, joined_at: Date.now() });
		if (rows.length === 1) t.bot_id = b.id;
		persist();
		systemLine(uid, t.id, `Added @${b.handle} to the channel`, { line: 'joined', bots: [b.id] });
		return json(200, { channel: view(uid, t) });
	});
	route('DELETE', '/api/channels/([^/]+)/members/([^/]+)', true, ({ uid, m }) => {
		const t = channelThread(uid, m[1]!);
		if (!t) return fail(404, 'not_found', 'Channel not found.');
		const rows = C.members[t.id] ?? [];
		const r = rows.find((x) => x.bot_id === m[2]);
		if (!r) return fail(404, 'not_found', 'That bot is not in this channel.');
		C.members[t.id] = rows.filter((x) => x !== r);
		const b = botById(uid, r.bot_id);
		systemLine(uid, t.id, `Removed @${b?.handle ?? 'bot'} from the channel`, { line: 'left', bots: [r.bot_id] });
		const next = C.members[t.id]![0];
		if (r.lead && next) {
			lead(uid, t.id, next.bot_id);
			const nb = botById(uid, next.bot_id);
			systemLine(uid, t.id, `@${nb?.handle ?? 'bot'} now leads the channel`, { line: 'lead', bots: [next.bot_id] });
		} else if (!next) t.bot_id = null;
		persist();
		save();
		return json(200, { channel: view(uid, t) });
	});
	route('PUT', '/api/channels/([^/]+)/lead', true, ({ uid, m, body }) => {
		const t = channelThread(uid, m[1]!);
		if (!t) return fail(404, 'not_found', 'Channel not found.');
		const id = String(body.bot_id ?? '');
		const rows = C.members[t.id] ?? [];
		if (!rows.some((r) => r.bot_id === id)) return fail(400, 'not_a_member', 'Only a bot in this channel can lead it.');
		if (!rows.find((r) => r.bot_id === id)!.lead) {
			lead(uid, t.id, id);
			persist();
			save();
			systemLine(uid, t.id, `@${botById(uid, id)?.handle ?? 'bot'} now leads the channel`, { line: 'lead', bots: [id] });
		}
		return json(200, { channel: view(uid, t) });
	});
	// every link between two bots, either direction, oldest first (the pair view)
	route('GET', '/api/bots/([^/]+)/links', true, ({ uid, m, q }) => {
		const a = decodeURIComponent(m[1]!);
		const b = q.get('with') ?? '';
		if (!b || a === b) return fail(400, 'invalid_request', 'Pick another bot.');
		if (!botById(uid, a) || !botById(uid, b)) return fail(404, 'not_found', 'Bot not found.');
		const links = C.links
			.filter((x) => x.user_id === uid && ((x.from_bot_id === a && x.to_bot_id === b) || (x.from_bot_id === b && x.to_bot_id === a)))
			.sort((x, y) => Number(x.created_at) - Number(y.created_at))
			.map(({ user_id: _u, root: _r, ...rest }) => rest);
		return json(200, { links });
	});
	route('GET', '/api/bot-links/([^/]+)/exchange', true, ({ uid, m }) => {
		const l = C.links.find((x) => x.id === m[1] && x.user_id === uid);
		if (!l) return fail(404, 'not_found', 'That exchange is gone.');
		const root = l.root || l.id;
		const links = C.links
			.filter((x) => x.user_id === uid && (x.id === root || x.root === root))
			.sort((a, b) => Number(a.created_at) - Number(b.created_at))
			.map(({ user_id: _u, root: _r, ...rest }) => rest);
		return json(200, { links });
	});
}

/** for unit tests */
export const _channelStore = C;
export { botsOf };
