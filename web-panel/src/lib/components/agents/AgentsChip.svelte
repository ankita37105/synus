<script lang="ts">
	// "10 agents · 6 running · 1 needs you" pill in a task header. Renders nothing while the task has
	// no agents. Click opens the agent panel on this task.
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import Dot from '../Dot.svelte';
	import Icon from '../Icon.svelte';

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
		{#if needs}
			<Dot state="waiting" size={7} />
		{:else if s.running}
			<Dot state="running" size={7} />
		{:else}
			<Icon name="users" size={12} />
		{/if}
		<span class="truncate tabular-nums">{parts.join(' · ')}</span>
	</button>
{/if}
