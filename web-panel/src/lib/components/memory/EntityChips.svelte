<script lang="ts">
	// Entities (people, services, features ...) the agents learned about; a click opens one.
	import type { MemEntity } from '$lib/api/types';

	interface Props {
		entities: MemEntity[];
		selected?: string | null;
		onselect: (e: MemEntity) => void;
		/** show at most this many until "Show all" */
		limit?: number;
	}
	let { entities, selected = null, onselect, limit = 18 }: Props = $props();
	let all = $state(false);
	const shown = $derived(all ? entities : entities.slice(0, limit));
</script>

{#if entities.length}
	<div class="flex flex-wrap gap-1.5" data-testid="entity-chips">
		{#each shown as e (e.id)}
			<button
				type="button"
				class="chip pressable"
				aria-pressed={selected === e.id}
				title={e.summary || e.name}
				onclick={() => onselect(e)}
				data-testid="entity-chip"
			>
				{e.name}<span class="text-xs text-subtle">{e.type}</span>
			</button>
		{/each}
		{#if entities.length > limit}
			<button type="button" class="chip pressable" onclick={() => (all = !all)}>
				{all ? 'Show fewer' : `Show all ${entities.length}`}
			</button>
		{/if}
	</div>
{/if}
