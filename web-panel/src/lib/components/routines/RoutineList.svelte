<script lang="ts">
	// Right panel "Routines" section: header with +, one row per routine, empty state, and the
	// old per-server cron jobs underneath as "Server jobs (legacy)" with a "Move to routine" action.
	import type { Routine } from '$lib/bots/types';
	import Icon from '$lib/components/Icon.svelte';
	import RoutineRow from './RoutineRow.svelte';
	import type { LegacyJob } from './schedule';

	interface Props {
		routines: Routine[];
		selectedId?: string | null;
		/** viewer timezone for schedule text */
		tz?: string;
		onopen?: (routine: Routine) => void;
		onadd?: () => void;
		legacy?: LegacyJob[];
		onmove?: (job: LegacyJob) => void;
		/** id prefix for the heading (several lists on one page) */
		id?: string;
	}
	let { routines, selectedId = null, tz, onopen, onadd, legacy = [], onmove, id = 'routines' }: Props = $props();
	const headId = $derived(`${id}-head`);
</script>

<section aria-labelledby={headId} class="flex flex-col gap-1" data-testid="routine-list">
	<div class="flex items-center justify-between px-3 pb-1 pt-2">
		<h3 id={headId} class="text-label text-fg">Routines</h3>
		{#if onadd}
			<button
				type="button"
				class="pressable grid h-8 w-8 coarse:h-11 coarse:w-11 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
				aria-label="Add routine"
				data-testid="routine-add"
				onclick={onadd}
			>
				<Icon name="plus" size={16} />
			</button>
		{/if}
	</div>

	{#if routines.length === 0}
		<p class="px-3 py-3 text-sm text-subtle" data-testid="routine-empty">No routines yet. Ask the bot, or add one.</p>
	{:else}
		<ul class="flex flex-col">
			{#each routines as r (r.id)}
				<li><RoutineRow routine={r} selected={selectedId === r.id} {tz} onclick={onopen} /></li>
			{/each}
		</ul>
	{/if}

	{#if legacy.length}
		<div class="mt-3 border-t border-border pt-3" data-testid="routine-legacy">
			<h4 class="meta px-3 pb-1">Server jobs (legacy)</h4>
			<ul class="flex flex-col">
				{#each legacy as j (j.id)}
					<li class="flex items-center gap-3 rounded-card px-3 py-2">
						<span class="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-raised text-subtle" aria-hidden="true">
							<Icon name="server" size={15} />
						</span>
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="truncate text-sm text-fg-2">{j.name}</span>
							<span class="truncate text-micro text-subtle">{j.schedule}{j.server ? ` · on ${j.server}` : ''}</span>
						</span>
						{#if onmove}
							<button
								type="button"
								class="pressable h-7 coarse:h-11 shrink-0 rounded-full border border-border-strong px-2.5 text-micro text-fg hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
								aria-label="Move to routine: {j.name}"
								data-testid="routine-legacy-move"
								onclick={() => onmove?.(j)}
							>
								Move to routine
							</button>
						{/if}
					</li>
				{/each}
			</ul>
		</div>
	{/if}
</section>
