// Where the live work view of a run lives: /b/<bot>/live/<task>, plus ?agent=<id> for one helper.
import { app } from '$lib/state/app.svelte';
import { bots } from '$lib/state/bots.svelte';
import { live } from '$lib/state/live.svelte';

export function liveRoute(botId: string, taskId: string, agentId?: string): string {
	const base = `/b/${encodeURIComponent(botId)}/live/${encodeURIComponent(taskId)}`;
	return agentId ? `${base}?agent=${encodeURIComponent(agentId)}` : base;
}

/** link to watch a task (or one of its helpers) live; '' when the task's bot is not known yet */
export function watchHref(taskId: string, agentId?: string): string {
	const task = live.tasks[taskId];
	if (!task) return '';
	const thread = app.threads.find((t) => t.id === task.thread_id);
	const bot = bots.byId(task.bot_id) ?? bots.botOf(thread);
	return bot ? liveRoute(bot.id, taskId, agentId) : '';
}
