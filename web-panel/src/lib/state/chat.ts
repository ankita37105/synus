// Shared "send a message" logic for /chat and /chat/[id].
import { api, ApiError } from '$lib/api';
import type { Message, SendPayload, Task } from '$lib/api/types';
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

/** Create a thread, send the first message, return the new thread id (or null on failure). */
export async function startThread(p: SendPayload): Promise<string | null> {
	let threadId: string | null = null;
	notices.noServer = false;
	try {
		const thread = await api.createThread({
			title: p.content.slice(0, 48),
			...(p.nodeId && p.nodeId !== 'auto' ? { node_id: p.nodeId } : {}),
			...(p.projectId ? { project_id: p.projectId } : {})
		});
		threadId = thread.id;
		app.threads = [thread, ...app.threads.filter((t) => t.id !== thread.id)];
		const r = await api.sendMessage(thread.id, body(p));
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
		const r = await api.sendMessage(threadId, body(p));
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
