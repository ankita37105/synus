<script lang="ts">
	// Checkbox list of servers a secret will be sealed for (one ciphertext each).
	import type { SynusNode } from '$lib/api/types';
	import Dot from './Dot.svelte';

	interface Props {
		nodes: SynusNode[];
		selected: string[];
		onchange: (ids: string[]) => void;
	}
	let { nodes, selected, onchange }: Props = $props();

	function toggle(id: string) {
		onchange(selected.includes(id) ? selected.filter((x) => x !== id) : [...selected, id]);
	}
</script>

<fieldset class="space-y-1.5">
	<legend class="label mb-1.5">Servers</legend>
	{#each nodes as n (n.id)}
		<label class="pressable flex cursor-pointer items-center gap-3 rounded-md border border-border px-3 py-2 hover:border-border-strong">
			<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={selected.includes(n.id)} onchange={() => toggle(n.id)} />
			<Dot state="done" size={7} label="Online:" />
			<span class="flex-1 truncate text-label font-normal">{n.name}</span>
			<span class="font-mono text-xs text-subtle" style="letter-spacing:0">{n.host}</span>
		</label>
	{/each}
</fieldset>
