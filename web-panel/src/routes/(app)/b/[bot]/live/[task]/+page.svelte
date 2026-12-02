<script lang="ts">
	// Full-page live work view of one run: /b/<bot>/live/<task>, or one helper with ?agent=<id>.
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { bots, botHref, threadHref } from '$lib/state/bots.svelte';
	import { live } from '$lib/state/live.svelte';
	import { agents } from '$lib/state/agents.svelte';
	import AgentLiveView from '$lib/components/live/AgentLiveView.svelte';
	import Icon from '$lib/components/Icon.svelte';

	const taskId = $derived(page.params.task ?? '');
	const agentId = $derived(page.url.searchParams.get('agent') || undefined);
	const task = $derived(live.tasks[taskId]);
	const bot = $derived(bots.byId(page.params.bot ?? ''));
	const thread = $derived(app.threads.find((t) => t.id === task?.thread_id));
	// back to the chat that run belongs to
	const chatHref = $derived(bot ? (thread ? threadHref(bot.id, thread.id, thread.id === bot.dm_thread_id) : botHref(bot)) : '/');
	const label = $derived(agentId ? (agents.get(taskId, agentId)?.name ?? 'helper') : (bot?.name ?? 'Synus'));
</script>

<svelte:head><title>Live · {label} · Synus</title></svelte:head>

<div class="mx-auto flex h-full min-h-0 w-full max-w-4xl flex-col" data-testid="live-page">
	<div class="flex shrink-0 items-center gap-2 px-4 pt-3 pb-2">
		<a href={chatHref} class="pressable inline-flex h-8 items-center gap-1 rounded-full pl-2 pr-3 text-sm text-muted hover:bg-hover hover:text-fg" data-testid="live-back">
			<Icon name="chevron-left" size={15} /> Back to chat
		</a>
	</div>
	<div class="min-h-0 flex-1 overflow-hidden border-t border-border">
		{#key `${taskId}/${agentId ?? ''}`}<AgentLiveView {taskId} {agentId} />{/key}
	</div>
</div>
