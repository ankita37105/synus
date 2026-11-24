<script lang="ts">
	// One agent in the panel grid, findings first: face (state on the face), name, a short status
	// word, then ONE line that says what it found or is doing, and the files it wrote. Time, steps,
	// tokens and cost sit in a single quiet line at the bottom. The whole card opens the agent; the
	// compact controls sit above that hit area and show on hover/focus.
	import type { SubAgent } from '$lib/api/types';
	import { duration } from '$lib/util/time';
	import Icon from '../Icon.svelte';
	import AgentControls from './AgentControls.svelte';
	import AgentFace from './AgentFace.svelte';
	import { STATUS, elapsedMs, fmtCost, fmtTokens, isFinal, oneLine } from './meta';

	interface Props {
		agent: SubAgent;
		selected?: boolean;
		onselect: () => void;
	}
	let { agent, selected = false, onselect }: Props = $props();

	const st = $derived(STATUS[agent.status]);
	const final = $derived(isFinal(agent.status));

	// no ticking clock: the total time shows once the agent is final
	const elapsed = $derived(final ? elapsedMs(agent, Date.now()) : 0);
	const tokens = $derived((agent.tokens_in || 0) + (agent.tokens_out || 0));
	const cost = $derived(fmtCost(agent.cost_usd));
	const written = $derived(agent.files.filter((f) => f.action === 'written').length);

	// the one line: a finding once done, the live step while running, a plain reason otherwise
	const line = $derived.by(() => {
		if (agent.status === 'waiting') return 'Needs your answer';
		if (agent.status === 'paused') return agent.current_step ? `Paused before: ${agent.current_step}` : 'Paused';
		if (agent.status === 'queued') return 'Waiting for a free slot';
		if (agent.status === 'failed') return agent.error ? oneLine(agent.error, 160) : 'Hit a problem';
		if (agent.status === 'stopped') return oneLine(agent.summary, 160) || 'Stopped';
		if (agent.status === 'done') return oneLine(agent.summary, 160) || 'Finished';
		return agent.current_step || 'Thinking…';
	});
	const detail = $derived(
		[
			final && agent.started_at ? duration(elapsed) : '',
			agent.steps.length ? `${agent.steps.length} step${agent.steps.length === 1 ? '' : 's'}` : '',
			agent.kind !== 'task' && tokens ? `${fmtTokens(tokens)} tok` : '',
			agent.kind !== 'task' ? cost : ''
		].filter(Boolean)
	);
</script>

<article
	class="card group relative flex flex-col gap-2 rounded-xl border p-3 transition-colors {selected
		? 'border-accent bg-surface'
		: agent.status === 'waiting'
			? 'border-[color:var(--st-waiting)] hover:bg-surface'
			: 'border-border hover:border-border-strong hover:bg-surface'}"
	data-testid="agent-card"
	data-agent-id={agent.id}
	data-status={agent.status}
	aria-labelledby="ag-{agent.id}-name"
>
	<!-- the whole card is the open target; controls are lifted above it -->
	<button
		type="button"
		class="absolute inset-0 rounded-xl focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
		aria-label="Open {agent.name}: {st.label}"
		aria-current={selected ? 'true' : undefined}
		onclick={onselect}
	></button>

	<div class="pointer-events-none flex items-center gap-2.5">
		<AgentFace id={agent.id} name={agent.name} status={agent.status} size={30} cut={selected ? 'var(--surface)' : 'var(--bg)'} />
		<div class="min-w-0 flex-1">
			<div class="flex items-center gap-1.5">
				<h3 class="truncate text-sm font-medium text-fg" id="ag-{agent.id}-name" title={agent.goal || undefined}>{agent.name}</h3>
				{#if agent.kind === 'task'}
					<span class="inline-flex shrink-0 items-center gap-1 text-xs text-subtle" title="A task delegated to a server"><Icon name="layers" size={11} /> Task</span>
				{/if}
				{#if agent.attempt > 1}<span class="shrink-0 text-xs text-subtle" title="Attempt {agent.attempt}">#{agent.attempt}</span>{/if}
			</div>
			<p class="truncate text-xs {agent.status === 'waiting' ? 'text-waiting' : agent.status === 'failed' ? 'text-danger' : 'text-subtle'}">
				{st.label}{#if agent.role && agent.role !== 'leaf' && agent.kind !== 'task'} · {agent.role}{/if}
			</p>
		</div>
		{#if written}
			<span class="inline-flex shrink-0 items-center gap-1 rounded-full bg-raised px-2 py-px text-xs tabular-nums text-muted" title="{written} {written === 1 ? 'file' : 'files'} written" data-testid="agent-card-files">
				<Icon name="file" size={11} />{written}
			</span>
		{/if}
	</div>

	<p
		class="pointer-events-none line-clamp-2 min-w-0 text-sm leading-snug {agent.status === 'failed'
			? 'text-danger'
			: agent.status === 'waiting'
				? 'text-waiting'
				: agent.status === 'done'
					? 'text-fg'
					: 'text-muted'}"
		data-testid="agent-current"
		title={agent.goal ? `Goal: ${agent.goal}` : undefined}
	>
		<span class={agent.status === 'running' ? 'shimmer' : ''}>{line}</span>
	</p>

	<div class="flex min-h-6 items-center gap-2 text-xs tabular-nums text-subtle">
		<span class="pointer-events-none min-w-0 truncate" data-testid="agent-card-detail" title={agent.kind !== 'task' && tokens ? `${agent.tokens_in} in, ${agent.tokens_out} out` : undefined}>{detail.join(' · ') || '–'}</span>
		<span class="relative z-sticky ml-auto shrink-0 {selected ? '' : 'opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100'}">
			<AgentControls taskId={agent.task_id} {agent} compact />
		</span>
	</div>
</article>

<style>
	.card {
		background: transparent;
	}
</style>
