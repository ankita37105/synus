<script lang="ts">
	// One agent in the panel grid/list: monogram, name and role, status, goal (2 lines), the step it
	// is on (shimmering while it runs), elapsed time, tokens and cost, a "needs you" marker and
	// compact controls. The whole card opens the agent; the controls sit above that hit area.
	import type { SubAgent } from '$lib/api/types';
	import { duration } from '$lib/util/time';
	import Badge from '../Badge.svelte';
	import Dot from '../Dot.svelte';
	import Icon from '../Icon.svelte';
	import AgentControls from './AgentControls.svelte';
	import { STATUS, agentHue, elapsedMs, fmtCost, fmtTokens, isFinal, monogram } from './meta';

	interface Props {
		agent: SubAgent;
		selected?: boolean;
		onselect: () => void;
	}
	let { agent, selected = false, onselect }: Props = $props();

	const st = $derived(STATUS[agent.status]);
	const working = $derived(agent.status === 'running' || agent.status === 'waiting');
	const final = $derived(isFinal(agent.status));
	const hue = $derived(agentHue(agent.id));
	const stepsDone = $derived(agent.steps.filter((s) => s.state !== 'running').length);

	let now = $state(Date.now());
	$effect(() => {
		if (final || !agent.started_at) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
	const elapsed = $derived(elapsedMs(agent, now));
	const tokens = $derived((agent.tokens_in || 0) + (agent.tokens_out || 0));
	const cost = $derived(fmtCost(agent.cost_usd));

	const line = $derived.by(() => {
		if (agent.status === 'waiting') return 'Waiting for your answer';
		if (agent.status === 'paused') return agent.current_step ? `Paused before: ${agent.current_step}` : 'Paused';
		if (agent.status === 'queued') return 'Waiting for a free slot';
		if (agent.status === 'failed') return agent.error || 'Failed';
		if (agent.status === 'stopped') return 'Stopped';
		if (agent.status === 'done') return agent.summary.trim().split('\n').find((l) => l.trim())?.replace(/^[#>*\-\s]+/, '') || 'Finished';
		return agent.current_step || 'Thinking…';
	});
</script>

<article
	class="group relative flex flex-col gap-2.5 rounded-lg border bg-transparent p-3.5 transition-colors {selected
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
		class="absolute inset-0 rounded-lg focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
		aria-label="Open {agent.name}: {st.label}"
		aria-current={selected ? 'true' : undefined}
		onclick={onselect}
	></button>

	<div class="pointer-events-none flex items-start gap-3">
		<span
			class="relative grid h-8 w-8 shrink-0 place-items-center rounded-full text-[11px] font-semibold tabular-nums"
			style="background: hsl({hue} 60% 55% / 0.16); color: hsl({hue} 70% 68%);"
			aria-hidden="true"
		>
			{monogram(agent.name)}
			<span class="absolute -bottom-0.5 -right-0.5 rounded-full bg-bg p-[2px]"><Dot state={st.dot} pulse={st.pulse} size={7} /></span>
		</span>
		<div class="min-w-0 flex-1">
			<div class="flex items-center gap-2">
				<h3 class="truncate text-label" id="ag-{agent.id}-name">{agent.name}</h3>
				{#if agent.kind === 'task'}
					<span class="inline-flex items-center gap-1 text-xs text-subtle" title="A task delegated to a server"><Icon name="layers" size={11} /> Task</span>
				{:else if agent.role && agent.role !== 'leaf'}
					<span class="truncate text-xs text-subtle">{agent.role}</span>
				{/if}
				{#if agent.attempt > 1}<span class="text-xs text-subtle" title="Attempt {agent.attempt}">#{agent.attempt}</span>{/if}
			</div>
			<p class="mt-0.5 line-clamp-2 text-sm text-muted" title={agent.goal}>{agent.goal || 'No goal reported yet'}</p>
		</div>
		<span class="shrink-0"><Badge tone={st.tone}>{st.label}</Badge></span>
	</div>

	<p
		class="pointer-events-none flex min-w-0 items-center gap-1.5 text-sm {agent.status === 'failed'
			? 'text-danger'
			: agent.status === 'waiting'
				? 'text-waiting'
				: 'text-muted'}"
		data-testid="agent-current"
	>
		{#if agent.status === 'waiting'}<Icon name="alert" size={13} class="shrink-0" />{:else if agent.status === 'done'}<Icon name="check" size={13} class="shrink-0 text-done" />{/if}
		<span class="truncate {agent.status === 'running' ? 'shimmer' : ''}">{line}</span>
	</p>

	<!-- progress: an indeterminate sweep while working, full when finished (the agent reports no total) -->
	<div class="pointer-events-none h-0.5 overflow-hidden rounded-full bg-raised" aria-hidden="true">
		{#if working}
			<div class="agent-sweep h-full w-1/3 rounded-full" style="background: var(--st-{agent.status === 'waiting' ? 'waiting' : 'running'})"></div>
		{:else if final}
			<div class="h-full w-full rounded-full" style="background: var(--st-{agent.status === 'done' ? 'done' : agent.status === 'failed' ? 'error' : 'waiting'}); opacity: {agent.status === 'stopped' ? 0.4 : 0.7}"></div>
		{:else if agent.status === 'paused'}
			<div class="h-full w-1/3 rounded-full opacity-60" style="background: var(--st-waiting)"></div>
		{/if}
	</div>

	<div class="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs tabular-nums text-subtle">
		<span class="pointer-events-none inline-flex items-center gap-1" title="Elapsed"><Icon name="clock" size={11} />{agent.started_at ? duration(elapsed) : '–'}</span>
		<span class="pointer-events-none inline-flex items-center gap-1" title="{stepsDone} steps finished"><Icon name="activity" size={11} />{agent.steps.length}</span>
		{#if agent.kind !== 'task'}
			<span class="pointer-events-none" title="{agent.tokens_in} in, {agent.tokens_out} out">{fmtTokens(tokens)} tok</span>
			{#if cost}<span class="pointer-events-none">{cost}</span>{/if}
		{/if}
		<span class="relative z-10 ml-auto {selected ? '' : 'opacity-80 group-hover:opacity-100 group-focus-within:opacity-100'}">
			<AgentControls taskId={agent.task_id} {agent} compact />
		</span>
	</div>
</article>

<style>
	.agent-sweep {
		animation: agent-sweep 1.6s ease-in-out infinite;
	}
	@keyframes agent-sweep {
		from {
			transform: translateX(-100%);
		}
		to {
			transform: translateX(300%);
		}
	}
</style>
