// Shared "send a message" logic for /chat and /chat/[id].
import { api } from '$lib/api';
import type { Message, SendPayload, Task } from '$lib/api/types';
import { app } from './app.svelte';
import { live } from './live.svelte';
import { toast } from './toast.svelte';

function track(r: { message: Message; task: Task }) {
	live.upsertMessage(r.message);
	live.setTasks([r.task]);
	// the REST snapshot of a brand-new task is authoritative until events arrive
	live.tasks[r.task.id] = live.tasks[r.task.id] ?? r.task;
}

/** Create a thread, send the first message, return the new thread id (or null on failure). */
export async function startThread(p: SendPayload): Promise<string | null> {
	let threadId: string | null = null;
	try {
		const thread = await api.createThread({ title: p.content.slice(0, 48), node_id: p.nodeId });
		threadId = thread.id;
		app.threads = [thread, ...app.threads.filter((t) => t.id !== thread.id)];
		const r = await api.sendMessage(thread.id, body(p));
		track(r);
		return thread.id;
	} catch (e) {
		toast.err(e);
		if (threadId) {
			await api.deleteThread(threadId).catch(() => {});
			app.threads = app.threads.filter((t) => t.id !== threadId);
		}
		return null;
	}
}

export async function sendInThread(threadId: string, p: SendPayload): Promise<boolean> {
	try {
		const r = await api.sendMessage(threadId, body(p));
		track(r);
		return true;
	} catch (e) {
		toast.err(e);
		return false;
	}
}

const body = (p: SendPayload) => ({
	content: p.content,
	node_id: p.nodeId,
	model_secret_id: p.secretId,
	...(p.model ? { model: p.model } : {}),
	mode: p.mode
});
