<script lang="ts">
	// Legacy one-line subagent card (a fleet lane in PlanLanes, or a subagent_delta row when the
	// agent panel has nothing for the task), drawn as a compact v2 WorkCard. The row toggles the log
	// tail; with `onopen` an "Open" button opens the agent panel on that agent
	// (docs/agent-panel-contract.md section 9).
	import type { SubagentRow } from '$lib/state/live.svelte';
	import type { WorkState } from '$lib/bots/types';
	import WorkCard from './cards/WorkCard.svelte';
	import Icon from './Icon.svelte';

	interface Props {
		sub: SubagentRow;
		/** open this agent in the agent panel; no button when absent */
		onopen?: () => void;
		/** live work view of this helper; a "Watch live" link shows while it runs */
		watchHref?: string;
	}
	let { sub, onopen, watchHref = '' }: Props = $props();
	const running = $derived(sub.state === 'running');
	const ws = $derived<WorkState>(sub.state === 'error' || sub.state === 'failed' ? 'failed' : running ? 'running' : 'done');
	let open = $state(false);
	const tail = $derived(sub.text.trim());
</script>

<div class="rise min-w-0" data-testid="subagent-card" data-state={ws}>
	<div class="flex items-stretch gap-1.5">
		<div class="min-w-0 flex-1">
			<WorkCard compact item={{ id: sub.id, title: sub.goal, state: ws, where: 'Subagent' }} onopen={() => (open = !open)} />
		</div>
		{#if onopen}
			<button
				type="button"
				class="pressable inline-flex shrink-0 items-center gap-1 rounded-card border border-border px-2.5 text-xs text-muted hover:bg-hover hover:text-fg"
				aria-label="Open {sub.goal} in the agents panel"
				title="Open in the agents panel"
				data-testid="subagent-open"
				onclick={onopen}
			>
				<Icon name="external" size={12} /> Open
			</button>
		{/if}
	</div>
	{#if running && watchHref}
		<a href={watchHref} class="pressable mt-1 inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs text-subtle hover:bg-hover hover:text-fg" data-testid="watch-live-helper" aria-label="Watch {sub.goal} live"><Icon name="activity" size={11} /> Watch live</a>
	{/if}
	{#if tail && (open || running)}
		<pre
			class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded-card border border-border px-3.5 py-2.5 font-mono text-[12.5px] leading-relaxed text-muted"
			style="letter-spacing:0">{tail}</pre>
	{/if}
</div>
