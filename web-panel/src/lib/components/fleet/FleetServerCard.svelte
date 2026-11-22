<script lang="ts">
	// One server on the Fleet page: name, a thin capacity bar and one quiet line
	// ("12/24 runs · 40 helpers · 3 queued"). Pressing it narrows the list to this server.
	import type { FleetServer } from '$lib/api/types';
	import Dot from '$lib/components/Dot.svelte';
	import { capacityLine, load } from './fleet';

	interface Props {
		server: FleetServer;
		selected?: boolean;
		needs?: number;
		onselect?: (id: string) => void;
	}
	let { server, selected = false, needs = 0, onselect }: Props = $props();
	const on = $derived(server.status === 'online');
	// the hub sends capacity null for offline servers and older links
	const cap = $derived(server.capacity ?? null);
	const fill = $derived(on ? load(cap) : 0);
	const full = $derived(on && !!cap && cap.max_runs > 0 && cap.running >= cap.max_runs);
</script>

<button
	type="button"
	class="fleet-card pressable flex w-full flex-col gap-2.5 rounded-card border p-3.5 text-left transition-colors duration-fast {selected
		? 'border-border-strong bg-active'
		: 'border-border bg-surface hover:bg-hover'}"
	aria-pressed={selected}
	onclick={() => onselect?.(server.id)}
	data-testid="fleet-server"
>
	<span class="flex items-center gap-2">
		<Dot state={on ? 'running' : 'idle'} pulse={false} label={on ? 'Online' : 'Offline'} />
		<span class="flex-1 truncate text-label font-medium text-fg">{server.name}</span>
		{#if needs > 0}
			<span class="meta" style="color:var(--st-waiting)">{needs} need you</span>
		{:else if !on}
			<span class="meta">Offline</span>
		{:else if full}
			<span class="meta">Full</span>
		{/if}
	</span>
	<span
		class="block h-1 w-full overflow-hidden rounded-full bg-raised"
		role="meter"
		aria-label="Runs in use on {server.name}"
		aria-valuemin={0}
		aria-valuemax={cap?.max_runs ?? 0}
		aria-valuenow={on ? (cap?.running ?? 0) : 0}
		aria-valuetext={!on ? 'Offline' : cap ? capacityLine(cap) : 'Load unknown'}
	>
		<span
			class="block h-full rounded-full transition-[width] duration-slow ease-out {on ? 'bg-running' : 'bg-subtle'}"
			style="width:{Math.round(fill * 100)}%"
		></span>
	</span>
	<span class="meta">{!on ? 'Offline · not taking work' : cap ? capacityLine(cap) : 'Load unknown'}</span>
</button>
