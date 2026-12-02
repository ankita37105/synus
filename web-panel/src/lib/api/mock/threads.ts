// Mock chats: threads CRUD and messages. Sending a message picks where the run goes (the chosen
// server, 'auto' = project pin / chat server / best server, or Synus cloud), answers 409
// no_server_ready / no_server_available, steers a running task, and starts the scripted run.
import { S, save, sleep, rid, emit, json, fail, strip, mine, node, inboxes, hubModelLists, svc, type Owned } from './state';
import { route } from './router';
import { bestNode, nodeNotReady } from './servers';
import { isHub } from './models';
import { projectBusy } from './projects';
import { runTask } from './run';
import { runCloudTask } from './cloudRun';
import { defaultBot, messageOut, threadBotId, threadOut } from './bots';
import { channelSend } from './channels';
import { reactionsOf } from './reactions';
import type { Message, SynusNode, Task, Thread } from '../types';

/** every body POSTed to /api/threads/{id}/messages, for tests to check the node_id the panel sends */
export const sendLog: Record<string, unknown>[] = [];

/** GET/POST /api/threads, DELETE /api/threads/{id}, GET/POST /api/threads/{id}/messages */
export function registerThreadRoutes() {
	route('GET', '/api/threads', true, ({ uid, q }) => {
		const bot = q.get('bot');
		if (bot && !S.bots.some((b) => b.user_id === uid && b.id === bot)) return fail(404, 'not_found', 'Bot not found.');
		return json(200, {
			threads: mine(S.threads, uid)
				.filter((t) => t.kind !== 'routine' && (!bot || threadBotId(uid, t) === bot))
				.map((t) => threadOut(uid, t))
				.sort((a, b) => Number(b.updated_at) - Number(a.updated_at))
		});
	});
	route('POST', '/api/threads', true, ({ uid, body }) => {
		if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'Pick a server for this chat.');
		if (body.project_id && !mine(S.projects, uid).some((p) => p.id === body.project_id))
			return fail(400, 'unknown_project', 'That project no longer exists.');
		const bot = body.bot_id ? S.bots.find((b) => b.user_id === uid && b.id === body.bot_id) : defaultBot(uid);
		if (!bot) return fail(400, 'invalid_bot_id', 'That bot does not exist.');
		if (bot.archived_at) return fail(409, 'bot_archived', 'This bot is archived. Restore it first.');
		const now = Date.now();
		const botNode = bot.node_id && bot.node_id !== 'cloud' ? bot.node_id : null;
		const t: Owned<Thread> = {
			id: rid('thr'), user_id: uid, title: body.title || 'New chat', node_id: body.node_id ?? botNode,
			project_id: body.project_id ?? null, created_at: now, updated_at: now, bot_id: bot.id, kind: 'topic'
		};
		S.threads.push(t);
		save();
		return json(201, { thread: threadOut(uid, t) });
	});
	route('DELETE', '/api/threads/([^/]+)', true, ({ uid, m }) => {
		S.threads = S.threads.filter((x) => !(x.id === m[1] && x.user_id === uid));
		S.messages = S.messages.filter((x) => x.thread_id !== m[1]);
		save();
		return json(204);
	});
	route('GET', '/api/threads/([^/]+)/messages', true, ({ uid, m }) => {
		const t = S.threads.find((x) => x.id === m[1] && x.user_id === uid);
		if (!t) return fail(404, 'not_found', 'Chat not found.');
		return json(200, { messages: S.messages.filter((x) => x.thread_id === t.id).map((x) => {
			const reactions = reactionsOf(uid, x.id);
			return reactions.length ? { ...messageOut(x), reactions } : messageOut(x);
		}) });
	});
	route('POST', '/api/threads/([^/]+)/messages', true, ({ uid, body, m }) => {
		sendLog.push({ thread_id: m[1], ...body });
		const t = S.threads.find((x) => x.id === m[1] && x.user_id === uid);
		if (!t) return fail(404, 'not_found', 'Chat not found.');
		const content = String(body.content ?? '').trim();
		if (!content) return fail(400, 'empty_message', 'Write something first.');
		// Phase 3: channel messages, bot handoffs ("ask @eng …") and the ping-pong guard demo
		const special = channelSend(uid, t, content, body);
		if (special) return special;
		// like the hub: bypass on the message is saved on the chat before its run starts
		if (typeof body.bypass === 'boolean') svc.missions.setBypass(uid, t.id, body.bypass);
		const proj = t.project_id ? S.projects.find((p) => p.id === t.project_id) : undefined;
		const choice = !body.node_id || body.node_id === 'auto' ? 'auto' : String(body.node_id);
		let n: Owned<SynusNode> | undefined;
		let cloud = false;
		const hubKey = (body.model_secret_id ? S.secrets.filter((x) => x.id === body.model_secret_id) : mine(S.secrets, uid)).find(
			(x) => x.user_id === uid && x.kind === 'model' && isHub(x)
		);
		// like the hub: a message sent while this chat's task runs joins that task (steer), whatever its server is doing now
		const busy = S.tasks.find((x) => x.thread_id === t.id && ['running', 'waiting', 'queued'].includes(x.status));
		// a chat that already ran on a server stays on it (the cloud is never remembered on a chat)
		const threadNode = t.node_id && t.node_id !== 'cloud' ? node(uid, t.node_id) : undefined;
		// 409 no_server_ready: the chosen server cannot take it now; the user decides (cloud this time / wait)
		const notReady = (s: Owned<SynusNode>) => {
			const reason = nodeNotReady(s);
			return reason
				? fail(409, 'no_server_ready', `Your server ${s.name} is not ready.`, { node_id: s.id, node_name: s.name, reason, cloud_available: mine(S.secrets, uid).some((x) => x.kind === 'model' && isHub(x)) })
				: null;
		};
		if (busy) {
			// handled below
		} else if (choice === 'cloud') {
			if (!hubKey) return fail(409, 'no_server_available', 'Add a model key stored on Synus to use Synus cloud.');
			cloud = true;
		} else if (choice === 'auto') {
			// like the hub: the project's pinned server first, then the chat's own server, else the best available one
			const pinned = proj?.node_id ? node(uid, proj.node_id) : threadNode;
			if (proj?.node_id || threadNode) {
				n = pinned;
				if (!n) return fail(409, 'no_server_available', 'This chat\'s server was removed. Connect a server or use Synus cloud.');
				const bad = notReady(n);
				if (bad) return bad;
			} else {
				n = bestNode(uid);
				if (!n) {
					if (!hubKey) return fail(409, 'no_server_available', 'No server is available. Connect a server in Settings → Servers.');
					cloud = true; // no usable server: run on Synus cloud with the key stored on Synus
				}
			}
		} else {
			n = node(uid, choice);
			if (!n) return fail(400, 'unknown_node', 'That server does not exist.');
			const bad = notReady(n);
			if (bad) return bad;
		}
		if (proj && !proj.node_id && n) {
			proj.node_id = n.id; // "Auto" projects are pinned when their first task starts
			proj.updated_at = new Date().toISOString();
		}
		if (busy) {
			t.updated_at = Date.now();
			const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, task_id: busy.id, created_at: Date.now(), author_kind: 'user' };
			S.messages.push(msg);
			inboxes.set(busy.id, [...(inboxes.get(busy.id) ?? []), content]);
			save();
			emit(uid, 'message', strip(msg), t.id);
			if (body.keep_working === true) svc.missions.keep(uid, t.id, content);
			return json(202, { message: strip(msg), task: strip(busy) });
		}
		if (!cloud) t.node_id = n?.id ?? null;
		if (t.title === 'New chat') t.title = content.slice(0, 48);
		t.updated_at = Date.now();
		const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, created_at: Date.now(), author_kind: 'user' };
		const task: Owned<Task> = {
			id: rid('tsk'), user_id: uid, thread_id: t.id, node_id: cloud ? 'cloud' : (n?.id ?? ''), title: content.slice(0, 80),
			status: 'queued', mode: body.mode ?? 'fast', model: body.model || 'mock-model',
			started_at: Date.now(), finished_at: null, steps_done: 0, bot_id: threadBotId(uid, t), origin: 'user'
		};
		if (body.model === 'auto') {
			// "Auto model": the hub picks one of the keys stored on Synus; the task shows which
			const meta = (hubKey?.meta ?? {}) as { default_model?: string };
			task.model = meta.default_model || (hubKey ? hubModelLists.get(hubKey.id)?.[0] : undefined) || 'mock-model';
			task.auto = true;
		}
		msg.task_id = task.id;
		S.messages.push(msg);
		S.tasks.push(task);
		save();
		emit(uid, 'message', strip(msg), t.id);
		emit(uid, 'task_update', strip(task), t.id);
		// "Keep working": the message is the mission's goal; cycles start once this task ends
		if (body.keep_working === true) svc.missions.keep(uid, t.id, content);
		// one running task per project: later ones queue until the project is free
		void (async () => {
			while (proj && !cloud && projectBusy(proj.id, task.id)) await sleep(300);
			if (cloud) await runCloudTask(uid, task, content, hubKey?.id ?? '');
			else await runTask(uid, task, content);
		})();
		return json(202, { message: strip(msg), task: strip(task) });
	});
}
