<script lang="ts">
	// The task's final answer (the main agent's last chat message for this task) plus one row per
	// agent: name, status, one-line summary and files. Failed or stopped agents offer Retry while
	// the task is still open.
	import type { SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { live } from '$lib/state/live.svelte';
	import { ms } from '$lib/util/time';
	import Button from '../Button.svelte';
	import Dot from '../Dot.svelte';
	import Icon from '../Icon.svelte';
	import Markdown from '../Markdown.svelte';
	import SpawnAgentModal from './SpawnAgentModal.svelte';
	import { STATUS, disabledReason, fmtCost, fmtTokens, isTaskOpen, oneLine } from './meta';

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
		<p class="text-xs tabular-nums text-subtle">
			{counts.join(' · ')}{#if sum.tokens_in + sum.tokens_out} · {fmtTokens(sum.tokens_in + sum.tokens_out)} tokens{/if}{#if sum.cost_usd} · {fmtCost(sum.cost_usd)}{/if}
		</p>
	</div>

	{#if final}
		<div class="rounded-lg border border-border bg-surface px-4 py-3 text-sm" data-testid="merged-final">
			<p class="eyebrow mb-1.5">Merged answer</p>
			<Markdown source={final.content} />
		</div>
	{:else if !open}
		<p class="text-sm text-subtle">The main agent did not post a final answer for this task.</p>
	{/if}

	{#if list.length}
		<div class="overflow-x-auto rounded-lg border border-border">
			<table class="w-full text-left text-sm">
				<thead class="text-xs text-subtle">
					<tr class="border-b border-border">
						<th scope="col" class="px-3 py-2 font-medium">Agent</th>
						<th scope="col" class="px-3 py-2 font-medium">Status</th>
						<th scope="col" class="px-3 py-2 font-medium">Summary</th>
						<th scope="col" class="px-3 py-2 font-medium">Files</th>
						<th scope="col" class="px-3 py-2"><span class="sr-only">Actions</span></th>
					</tr>
				</thead>
				<tbody>
					{#each list as a (a.id)}
						{@const st = STATUS[a.status]}
						{@const retryWhy = disabledReason(a, 'retry', ctx)}
						<tr class="border-b border-border last:border-0 align-top" data-testid="merged-row" data-status={a.status}>
							<td class="px-3 py-2">
								<button type="button" class="text-left font-medium hover:underline" onclick={() => agentsPanel.show(taskId, a.id)}>{a.name}</button>
							</td>
							<td class="whitespace-nowrap px-3 py-2"><span class="inline-flex items-center gap-1.5"><Dot state={st.dot} pulse={false} size={7} /> {st.label}</span></td>
							<td class="px-3 py-2 text-muted">{oneLine(a.summary) || (a.status === 'failed' ? a.error || 'No summary' : a.status === 'done' ? 'No summary' : '–')}</td>
							<td class="px-3 py-2 text-muted">
								{#if a.files.filter((f) => f.action === 'written').length}
									<span class="inline-flex flex-wrap gap-x-2 gap-y-0.5">
										{#each a.files.filter((f) => f.action === 'written').slice(0, 3) as f (f.path)}
											<span class="inline-flex items-center gap-1 font-mono text-[12px]" style="letter-spacing:0"><Icon name="file" size={11} />{f.path.split('/').at(-1)}</span>
										{/each}
										{#if a.files.filter((f) => f.action === 'written').length > 3}<span class="text-xs">+{a.files.filter((f) => f.action === 'written').length - 3}</span>{/if}
									</span>
								{:else}–{/if}
							</td>
							<td class="px-3 py-2 text-right">
								{#if (a.status === 'failed' || a.status === 'stopped') && a.kind !== 'task'}
									{#if retryWhy}
										<span class="text-xs text-subtle" title={retryWhy}>{open ? 'Retry unavailable' : 'Task finished'}</span>
									{:else}
										<Button size="sm" onclick={() => (retrying = a)} label="Retry {a.name}"><Icon name="retry" size={13} /> Retry</Button>
									{/if}
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>

{#if retrying}
	<SpawnAgentModal {taskId} retryOf={retrying} open={!!retrying} onclose={() => (retrying = null)} />
{/if}
