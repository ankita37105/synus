<script lang="ts">
	// Key findings first: the task's final answer (the main agent's last chat message for this task),
	// then one row per agent: face, name, the line it ended on and the files it wrote. Usage (tokens,
	// cost) is one quiet line at the end. Failed or stopped agents offer Retry while
	// the task is still open.
	import type { SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { live } from '$lib/state/live.svelte';
	import { ms } from '$lib/util/time';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';
	import Markdown from '../Markdown.svelte';
	import AgentFace from './AgentFace.svelte';
	import SpawnAgentModal from './SpawnAgentModal.svelte';
	import { STATUS, baseName, disabledReason, fmtCost, fmtTokens, isTaskOpen, oneLine } from './meta';

	interface Props {
		taskId: string;
	}
	let { taskId }: Props = $props();

	const task = $derived(live.tasks[taskId]);
	const open = $derived(isTaskOpen(task));
	const list = $derived(agents.list(taskId));
	const sum = $derived(agents.summary(taskId));
	const ctx = $derived({ supported: agents.supported[taskId] !== false, taskOpen: open });
	const final = $derived.by(() => {
		const threadId = task?.thread_id;
		if (!threadId) return null;
		const msgs = (live.messages[threadId] ?? []).filter((m) => m.task_id === taskId && m.role === 'assistant' && m.content.trim());
		return msgs.sort((a, b) => ms(a.created_at) - ms(b.created_at)).at(-1) ?? null;
	});

	let retrying = $state<SubAgent | null>(null);
	const usage = $derived(
		[sum.tokens_in + sum.tokens_out ? `${fmtTokens(sum.tokens_in + sum.tokens_out)} tokens` : '', sum.cost_usd ? fmtCost(sum.cost_usd) : ''].filter(Boolean).join(' · ')
	);
	const counts = $derived(
		[
			sum.done && `${sum.done} done`,
			sum.failed && `${sum.failed} failed`,
			sum.stopped && `${sum.stopped} stopped`,
			sum.running + sum.queued + sum.paused + sum.waiting && `${sum.running + sum.queued + sum.paused + sum.waiting} still open`
		].filter(Boolean) as string[]
	);
</script>

<section class="space-y-3" aria-labelledby="ms-{taskId}" data-testid="merged-summary">
	<div class="flex flex-wrap items-baseline justify-between gap-2">
		<h3 class="text-label" id="ms-{taskId}">{open ? 'Results so far' : 'Final summary'}</h3>
		<p class="text-xs tabular-nums text-subtle">{counts.join(' · ')}</p>
	</div>

	{#if final}
		<div class="rounded-xl border border-border bg-surface px-4 py-3 text-sm" data-testid="merged-final">
			<p class="eyebrow mb-1.5">Key findings</p>
			<Markdown source={final.content} />
		</div>
	{:else if !open}
		<p class="text-sm text-subtle">The main agent did not post a final answer for this task.</p>
	{/if}

	{#if list.length}
		<!-- one row per agent, finding first: face, name, the line it ended on, the files it wrote -->
		<ul class="divide-y divide-border overflow-hidden rounded-xl border border-border" aria-label="Agent results">
			{#each list as a (a.id)}
				{@const st = STATUS[a.status]}
				{@const retryWhy = disabledReason(a, 'retry', ctx)}
				{@const written = a.files.filter((f) => f.action === 'written')}
				{@const finding = oneLine(a.summary) || (a.status === 'failed' ? a.error || 'Hit a problem' : a.status === 'done' ? 'Finished without a summary' : st.label)}
				<li class="flex items-start gap-2.5 px-3 py-2.5" data-testid="merged-row" data-status={a.status}>
					<AgentFace id={a.id} name={a.name} status={a.status} size={24} cut="var(--bg)" />
					<div class="min-w-0 flex-1">
						<div class="flex items-baseline gap-2">
							<button type="button" class="truncate text-left text-sm font-medium hover:underline" onclick={() => agentsPanel.show(taskId, a.id)}>{a.name}</button>
							<span class="shrink-0 text-xs {a.status === 'failed' ? 'text-danger' : 'text-subtle'}">{st.label}</span>
						</div>
						<p class="line-clamp-2 text-sm {a.status === 'failed' ? 'text-danger' : 'text-muted'}">{finding}</p>
						{#if written.length}
							<p class="mt-1 flex flex-wrap gap-1.5">
								{#each written.slice(0, 3) as f (f.path)}
									<span class="inline-flex max-w-[14rem] items-center gap-1 rounded-full bg-raised px-2 py-px font-mono text-[12px] text-muted" style="letter-spacing:0" title={f.path}><Icon name="file" size={11} /><span class="truncate">{baseName(f.path)}</span></span>
								{/each}
								{#if written.length > 3}<span class="text-xs text-subtle">+{written.length - 3}</span>{/if}
							</p>
						{/if}
					</div>
					{#if (a.status === 'failed' || a.status === 'stopped') && a.kind !== 'task'}
						<span class="shrink-0">
							{#if retryWhy}
								<span class="text-xs text-subtle" title={retryWhy}>{open ? 'Retry unavailable' : 'Task finished'}</span>
							{:else}
								<Button size="sm" onclick={() => (retrying = a)} label="Retry {a.name}"><Icon name="retry" size={13} /> Retry</Button>
							{/if}
						</span>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}

	{#if usage}<p class="text-xs tabular-nums text-subtle" data-testid="merged-usage" title="{sum.tokens_in} tokens in, {sum.tokens_out} out">Used {usage}</p>{/if}
</section>

{#if retrying}
	<SpawnAgentModal {taskId} retryOf={retrying} open={!!retrying} onclose={() => (retrying = null)} />
{/if}
