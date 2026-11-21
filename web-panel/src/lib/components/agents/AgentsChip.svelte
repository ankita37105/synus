<script lang="ts">
	// "10 agents · 6 running · 1 needs you" pill in a task header. Renders nothing while the task has
	// no agents. Click opens the agent panel on this task.
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import Dot from '../Dot.svelte';
	import Icon from '../Icon.svelte';
	import AgentFace from './AgentFace.svelte';

	interface Props {
		taskId: string;
	}
	let { taskId }: Props = $props();

	const s = $derived(agents.summary(taskId));
	const needs = $derived(agents.needsUser(taskId).length);
	const active = $derived(s.running + s.queued + s.paused);
	const parts = $derived.by(() => {
		const out = [`${s.total} ${s.total === 1 ? 'agent' : 'agents'}`];
		if (s.running) out.push(`${s.running} running`);
		if (s.paused) out.push(`${s.paused} paused`);
		if (needs) out.push(`${needs} needs you`);
		if (!active && !needs) {
			if (s.done) out.push(`${s.done} done`);
			if (s.failed) out.push(`${s.failed} failed`);
		}
		return out;
	});
	const showing = $derived(agentsPanel.open && agentsPanel.taskId === taskId);
	// up to three small faces, the ones that need you or are working first
	const RANK: Record<string, number> = { waiting: 0, running: 1, paused: 2, queued: 3, failed: 4, done: 5, stopped: 6 };
	const faces = $derived(
		agents
			.list(taskId)
			.filter((a) => a.kind !== 'task')
			.slice()
			.sort((a, b) => (RANK[a.status] ?? 9) - (RANK[b.status] ?? 9))
			.slice(0, 3)
	);
</script>

{#if s.total > 0}
	<button
		type="button"
		class="pressable inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-px text-xs font-normal {needs
			? 'border-[color:var(--st-waiting)] text-fg'
			: 'border-border text-muted hover:text-fg'} {showing ? 'bg-raised' : 'hover:bg-hover'}"
		aria-label="{parts.join(', ')}. Open the agent panel"
		aria-pressed={showing}
		data-testid="agents-chip"
		data-needs={needs || undefined}
		onclick={(e) => {
			e.stopPropagation();
			agentsPanel.show(taskId);
		}}
	>
		{#if faces.length}
			<span class="-ml-1 flex shrink-0 -space-x-1.5" aria-hidden="true">
				{#each faces as a (a.id)}<AgentFace id={a.id} name={a.name} status={a.status} size={16} cut="var(--bg)" />{/each}
			</span>
		{/if}
		{#if needs}
			<Dot state="waiting" size={7} />
		{:else if s.running && !faces.length}
			<Dot state="running" size={7} />
		{:else if !faces.length}
			<Icon name="users" size={12} />
		{/if}
		<span class="truncate tabular-nums">{parts.join(' · ')}</span>
	</button>
{/if}
