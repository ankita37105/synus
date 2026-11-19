<script lang="ts">
	// Legacy one-line subagent card (a fleet lane in PlanLanes, or a subagent_delta row when the
	// agent panel has nothing for the task). With `onopen` it gets an "Open" button that opens the
	// agent panel on that agent (docs/agent-panel-contract.md section 9).
	import type { SubagentRow } from '$lib/state/live.svelte';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';

	interface Props {
		sub: SubagentRow;
		/** open this agent in the agent panel; no button when absent */
		onopen?: () => void;
	}
	let { sub, onopen }: Props = $props();
	const running = $derived(sub.state === 'running');
	const dot = $derived(
		sub.state === 'error' || sub.state === 'failed' ? 'error' : running ? 'running' : 'done'
	);
	let open = $state(false);
	const tail = $derived(sub.text.trim());
</script>

<div class="rise rounded-lg border border-border bg-transparent" data-testid="subagent-card">
	<div class="flex items-stretch">
		<button
			type="button"
			class="pressable flex min-w-0 flex-1 items-center gap-3 rounded-lg px-3.5 py-2.5 text-left hover:bg-surface"
			aria-expanded={open}
			onclick={() => (open = !open)}
		>
			<Dot state={dot} />
			<span class="min-w-0 flex-1">
				<span class="eyebrow block">Subagent</span>
				<span class="block truncate text-label font-normal">{sub.goal}</span>
			</span>
			<span class="text-xs text-subtle">{running ? 'Working' : dot === 'error' ? 'Failed' : 'Done'}</span>
		</button>
		{#if onopen}
			<button
				type="button"
				class="pressable my-1.5 mr-1.5 inline-flex shrink-0 items-center gap-1 rounded-md px-2 text-xs text-muted hover:bg-hover hover:text-fg"
				aria-label="Open {sub.goal} in the agents panel"
				title="Open in the agents panel"
				data-testid="subagent-open"
				onclick={onopen}
			>
				<Icon name="external" size={12} /> Open
			</button>
		{/if}
	</div>
	{#if tail && (open || running)}
		<pre
			class="max-h-40 overflow-auto whitespace-pre-wrap border-t border-border px-3.5 py-2.5 font-mono text-[12.5px] leading-relaxed text-muted"
			style="letter-spacing:0">{tail}</pre>
	{/if}
</div>
