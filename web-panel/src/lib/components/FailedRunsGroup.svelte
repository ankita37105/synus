<script lang="ts">
	// Two or more failed runs in a row (typically mission cycles hitting the same provider error),
	// folded into one line: count, cycle range and the last error. Expanding shows each run.
	import type { Task } from '$lib/api/types';
	import TaskBlock, { missionCycle } from './TaskBlock.svelte';
	import Icon from './Icon.svelte';

	let { tasks }: { tasks: Task[] } = $props();
	let open = $state(false);

	const cycles = $derived(tasks.map((t) => missionCycle(t.title)).filter((c): c is number => c != null));
	const label = $derived.by(() => {
		if (cycles.length === tasks.length && cycles.length > 0) {
			const lo = Math.min(...cycles);
			const hi = Math.max(...cycles);
			return `${tasks.length} mission cycles failed · cycles ${lo === hi ? lo : `${lo}–${hi}`}`;
		}
		return `${tasks.length} runs failed`;
	});
	const lastError = $derived((tasks[tasks.length - 1]?.error ?? '').split('\n')[0]!.trim());
	const sameError = $derived(tasks.every((t) => (t.error ?? '').split('\n')[0]!.trim() === lastError));
</script>

<div class="rounded-lg border border-border px-3 py-2" data-testid="failed-runs-group">
	<button
		type="button"
		class="pressable flex w-full items-start gap-2 text-left text-sm"
		aria-expanded={open}
		onclick={() => (open = !open)}
	>
		<span class="mt-[7px] h-2 w-2 shrink-0 rounded-full bg-danger"></span>
		<span class="min-w-0 flex-1">
			<span class="text-fg">{label}</span>
			{#if lastError}
				<span class="mt-0.5 block truncate text-xs text-danger" title={lastError}>{sameError ? '' : 'Last: '}{lastError}</span>
			{/if}
		</span>
		<span class="inline-flex shrink-0 items-center gap-1 text-xs text-subtle">
			{open ? 'Hide' : 'Show'}
			<Icon name="chevron-right" size={12} class="transition-transform {open ? 'rotate-90' : ''}" />
		</span>
	</button>
	{#if open}
		<div class="mt-2 space-y-2 border-t border-border pt-2">
			{#each tasks as t (t.id)}<div data-task-anchor={t.id}><TaskBlock taskId={t.id} /></div>{/each}
		</div>
	{/if}
</div>
