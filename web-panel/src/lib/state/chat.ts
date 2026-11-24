// Shared "send a message" logic for /chat and /chat/[id].
import { goto } from '$app/navigation';
import { api, ApiError } from '$lib/api';
import type { FileInfo, Message, NoServerReady, SendPayload, Task } from '$lib/api/types';
import { app } from './app.svelte';
import { bots, threadHref } from './bots.svelte';
import { live } from './live.svelte';
import { threadSettings } from './missions.svelte';
import { notices } from './notices.svelte';
import { toast } from './toast.svelte';

function track(r: { message: Message; task: Task }) {
	live.upsertMessage(r.message);
	live.setTasks([r.task]);
	// the REST snapshot of a brand-new task is authoritative until events arrive
	live.tasks[r.task.id] = live.tasks[r.task.id] ?? r.task;
}

const REASONS = ['offline', 'installing', 'updating', 'agent_down', 'error', 'no_model_key'] as const;

/** Reads a 409 no_server_ready body (null for any other error). */
export function notReadyOf(e: unknown): NoServerReady | null {
	if (!(e instanceof ApiError) || e.code !== 'no_server_ready') return null;
	const d = e.data ?? {};
	const reason = REASONS.find((r) => r === d.reason) ?? 'offline';
	return {
		reason,
		cloud_available: d.cloud_available === true,
		...(typeof d.node_id === 'string' ? { node_id: d.node_id } : {}),
		...(typeof d.node_name === 'string' ? { node_name: d.node_name } : {})
	};
}

/**
 * 409 no_server_available / no_server_ready become friendly inline notices instead of a toast.
 * `again` re-sends the same message in Synus cloud (only offered when the hub says it can).
 */
function report(e: unknown, again?: () => Promise<boolean>) {
	if (e instanceof ApiError && e.code === 'no_server_available') {
		notices.noServer = true;
		return;
	}
	const nr = notReadyOf(e);
	if (nr) {
		notices.notReady = { ...nr, runInCloud: again ?? (async () => false) };
		return;
	}
	toast.err(e);
}

/** Upload attachments into the chat and tell the agent their ids (it reads them with read_file). */
async function attach(threadId: string, p: SendPayload): Promise<{ payload: SendPayload; uploaded: FileInfo[] }> {
	if (!p.files?.length) return { payload: p, uploaded: [] };
	const done: FileInfo[] = [];
	try {
		for (const f of p.files) done.push(await api.uploadFile(f, threadId));
	} catch (e) {
		for (const f of done) await api.deleteFile(f.id).catch(() => {});
		throw e;
	}
	const refs = done.map((f) => `[Attached file: ${f.name} (file_id: ${f.id})]`).join(String.fromCharCode(10));
	return { payload: { ...p, content: `${p.content}${p.content ? String.fromCharCode(10, 10) : ''}${refs}`.trim() }, uploaded: done };
}

/** The same message for Synus cloud: only a key stored on Synus can run there, otherwise let the hub pick ("Auto model"). */
function forCloud(p: SendPayload): SendPayload {
	const hubKey =
		app.models.some((m) => m.secret_id === p.secretId && m.storage === 'hub') ||
		(!p.secretId && app.models.some((m) => m.pool && m.model === p.model)); // a pool alias
	return { ...p, nodeId: 'cloud', ...(hubKey ? {} : { secretId: '', model: 'auto' }) };
}

/** Create a thread, send the first message, return the new thread id (or null on failure). */
export async function startThread(p: SendPayload, botId?: string | null): Promise<string | null> {
	let threadId: string | null = null;
	notices.clear();
	try {
		const thread = await api.createThread({
			title: (p.content || p.files?.[0]?.name || 'New chat').slice(0, 48),
			// "cloud" is a per-message choice, not a server the chat is pinned to
			...(p.nodeId && p.nodeId !== 'auto' && p.nodeId !== 'cloud' ? { node_id: p.nodeId } : {}),
			...(p.projectId ? { project_id: p.projectId } : {}),
			...(botId && !bots.unsupported ? { bot_id: botId } : {})
		});
		threadId = thread.id;
		app.threads = [thread, ...app.threads.filter((t) => t.id !== thread.id)];
		// Bypass chosen on the new-chat page rides on the first message (the hub saves it before the run
		// starts); show it on the chat right away
		if (p.bypass !== undefined) threadSettings.bypass = { ...threadSettings.bypass, [thread.id]: p.bypass };
		const { payload, uploaded } = await attach(thread.id, p);
		let r;
		try {
			r = await api.sendMessage(thread.id, body(payload));
		} catch (e) {
			for (const f of uploaded) await api.deleteFile(f.id).catch(() => {});
			throw e;
		}
		track(r);
		// an "Auto" project gets pinned to a server when its first task starts
		if (p.projectId) void app.refreshProjects().catch(() => {});
		return thread.id;
	} catch (e) {
		report(e, async () => {
			// the empty chat was removed: start a fresh one, in Synus cloud this time
			const id = await startThread(forCloud(p), botId);
			if (id) await goto(threadHref(botId || bots.default?.id || 'default', id));
			return !!id;
		});
		if (threadId) {
			await api.deleteThread(threadId).catch(() => {});
			app.threads = app.threads.filter((t) => t.id !== threadId);
		}
		return null;
	}
}

export async function sendInThread(threadId: string, p: SendPayload): Promise<boolean> {
	notices.clear();
	try {
		const { payload, uploaded } = await attach(threadId, p);
		try {
			track(await api.sendMessage(threadId, body(payload)));
		} catch (e) {
			// not accepted: the draft stays in the composer, so drop the copies we uploaded for it
			for (const f of uploaded) await api.deleteFile(f.id).catch(() => {});
			throw e;
		}
		void app.refreshProjects().catch(() => {});
		return true;
	} catch (e) {
		report(e, () => sendInThread(threadId, forCloud(p)));
		return false;
	}
}

const body = (p: SendPayload) => ({
	content: p.content,
	node_id: p.nodeId || 'auto',
	...(p.secretId ? { model_secret_id: p.secretId } : {}),
	...(p.model ? { model: p.model } : {}),
	mode: p.mode,
	// Keep working: start a mission on this chat with this message as the goal (autonomy contract 4.2)
	...(p.keepWorking ? { keep_working: true } : {}),
	// the chat's Bypass, saved before this message's run starts
	...(p.bypass !== undefined ? { bypass: p.bypass } : {})
});
