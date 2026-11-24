<script lang="ts">
	// One routine in the right panel list: clock, name, schedule in plain words, state chips, last run dot.
	import type { Routine } from '$lib/bots/types';
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import { OUTCOME_LABEL, awaitingEnable, latestRun, schedulesText } from './schedule';

	interface Props {
		routine: Routine;
		/** highlighted when its editor is open */
		selected?: boolean;
		/** viewer timezone for the schedule text (defaults to the browser's) */
		tz?: string;
		onclick?: (routine: Routine) => void;
	}
	let { routine, selected = false, tz, onclick }: Props = $props();

	const when = $derived(schedulesText(routine.schedules, tz));
	const last = $derived(latestRun(routine.runs));
	const botMade = $derived(awaitingEnable(routine));
	const dotState = $derived(
		last?.outcome === 'posted' ? 'done' : last?.outcome === 'failed' ? 'error' : 'idle'
	) as 'done' | 'error' | 'idle';
</script>

<button
	type="button"
	data-testid="routine-row"
	data-enabled={routine.enabled}
	aria-current={selected ? 'true' : undefined}
	class="pressable group flex w-full items-start gap-3 rounded-card px-3 py-2.5 text-left hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {selected
		? 'bg-active'
		: ''}"
	onclick={() => onclick?.(routine)}
>
	<span
		class="mt-0.5 grid h-7 w-7 shrink-0 place-items-center rounded-full {routine.enabled
			? 'bg-done-soft text-done'
			: 'bg-raised text-subtle'}"
		aria-hidden="true"
	>
		<Icon name="clock" size={16} />
	</span>
	<span class="flex min-w-0 flex-1 flex-col gap-0.5">
		<span class="flex min-w-0 items-center gap-2">
			<span class="truncate text-label {routine.enabled ? 'text-fg' : 'text-muted'}">{routine.name || 'Untitled routine'}</span>
			{#if !routine.enabled}
				<span class="shrink-0 rounded-full bg-raised px-1.5 text-micro text-muted" data-testid="routine-off">Off</span>
			{/if}
		</span>
		<span class="text-sm text-subtle">{when}</span>
		{#if botMade}
			<span class="text-micro text-muted" data-testid="routine-bot-made">Made by bot · turn it on to start</span>
		{/if}
	</span>
	{#if last}
		<span class="mt-2 flex shrink-0 items-center" title="Last run: {OUTCOME_LABEL[last.outcome]}">
			<Dot state={dotState} pulse={false} label="Last run: {OUTCOME_LABEL[last.outcome]}" />
		</span>
	{/if}
</button>
