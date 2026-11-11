// Shared "send a message" logic for /chat and /chat/[id].
import { api, ApiError } from '$lib/api';
import type { FileInfo, Message, SendPayload, Task } from '$lib/api/types';
import { app } from './app.svelte';
import { live } from './live.svelte';
import { notices } from './notices.svelte';
import { toast } from './toast.svelte';

function track(r: { message: Message; task: Task }) {
	live.upsertMessage(r.message);
	live.setTasks([r.task]);
	// the REST snapshot of a brand-new task is authoritative until events arrive
	live.tasks[r.task.id] = live.tasks[r.task.id] ?? r.task;
}

/** 409 no_server_available becomes a friendly inline notice instead of a toast. */
function report(e: unknown) {
	if (e instanceof ApiError && e.code === 'no_server_available') notices.noServer = true;
	else toast.err(e);
}

/** Upload attachments into the chat and tell the agent their ids (it reads them with read_file). */
async function attach(threadId: string, p: SendPayload): Promise<SendPayload> {
	if (!p.files?.length) return p;
	const done: FileInfo[] = [];
	try {
		for (const f of p.files) done.push(await api.uploadFile(f, threadId));
	} catch (e) {
		for (const f of done) await api.deleteFile(f.id).catch(() => {});
		throw e;
	}
	const refs = done.map((f) => `[Attached file: ${f.name} (file_id: ${f.id})]`).join(String.fromCharCode(10));
	return { ...p, content: `${p.content}${p.content ? String.fromCharCode(10, 10) : ''}${refs}`.trim() };
}

/** Create a thread, send the first message, return the new thread id (or null on failure). */
export async function startThread(p: SendPayload): Promise<string | null> {
	let threadId: string | null = null;
	notices.noServer = false;
	try {
		const thread = await api.createThread({
			title: (p.content || p.files?.[0]?.name || 'New chat').slice(0, 48),
			// "cloud" is a per-message choice, not a server the chat is pinned to
			...(p.nodeId && p.nodeId !== 'auto' && p.nodeId !== 'cloud' ? { node_id: p.nodeId } : {}),
			...(p.projectId ? { project_id: p.projectId } : {})
		});
		threadId = thread.id;
		app.threads = [thread, ...app.threads.filter((t) => t.id !== thread.id)];
		const r = await api.sendMessage(thread.id, body(await attach(thread.id, p)));
		track(r);
		// an "Auto" project gets pinned to a server when its first task starts
		if (p.projectId) void app.refreshProjects().catch(() => {});
		return thread.id;
	} catch (e) {
		report(e);
		if (threadId) {
			await api.deleteThread(threadId).catch(() => {});
			app.threads = app.threads.filter((t) => t.id !== threadId);
		}
		return null;
	}
}

export async function sendInThread(threadId: string, p: SendPayload): Promise<boolean> {
	notices.noServer = false;
	try {
		const r = await api.sendMessage(threadId, body(await attach(threadId, p)));
		track(r);
		void app.refreshProjects().catch(() => {});
		return true;
	} catch (e) {
		report(e);
		return false;
	}
}

const body = (p: SendPayload) => ({
	content: p.content,
	node_id: p.nodeId || 'auto',
	...(p.secretId ? { model_secret_id: p.secretId } : {}),
	...(p.model ? { model: p.model } : {}),
	mode: p.mode
});
