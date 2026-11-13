<script lang="ts">
	// Which of the user's servers may use an item: all (including future ones) or selected ones.
	import { app } from '$lib/state/app.svelte';
	import { vaultPinState } from '$lib/vault/pins.svelte';
	import { vaultPins } from '$lib/vault/pins.svelte';
	import { vault } from '$lib/vault/vault.svelte';

	interface Props {
		scope: 'all' | string[];
	}
	let { scope = $bindable('all') }: Props = $props();

	const nodes = $derived(app.nodes);
	const verified = (id: string) => {
		const k = vault.nodeInfo.find((n) => n.nodeId === id);
		return vaultPinState(id, k?.reportedPub, vaultPins.map) === 'pinned';
	};
	const mode = $derived(scope === 'all' ? 'all' : 'selected');
	function setMode(m: 'all' | 'selected') {
		scope = m === 'all' ? 'all' : nodes.filter((n) => verified(n.id)).map((n) => n.id);
	}
	function toggle(id: string) {
		const cur = scope === 'all' ? [] : scope;
		scope = cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id];
	}
</script>

<fieldset class="space-y-2">
	<legend class="label mb-1.5">Servers that can use this</legend>
	<label class="flex cursor-pointer items-center gap-2.5 text-sm">
		<input type="radio" name="scope" class="h-4 w-4 accent-[var(--accent)]" checked={mode === 'all'} onchange={() => setMode('all')} />
		All my servers (including ones I add later)
	</label>
	<label class="flex cursor-pointer items-center gap-2.5 text-sm">
		<input type="radio" name="scope" class="h-4 w-4 accent-[var(--accent)]" checked={mode === 'selected'} onchange={() => setMode('selected')} />
		Only selected servers
	</label>
	{#if mode === 'selected'}
		<ul class="space-y-1.5 pl-6">
			{#each nodes as n (n.id)}
				<li>
					<label class="flex cursor-pointer items-center gap-2.5 text-sm">
						<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={Array.isArray(scope) && scope.includes(n.id)} onchange={() => toggle(n.id)} />
						<span class="truncate">{n.name}</span>
						{#if !verified(n.id)}<span class="text-xs text-subtle">not verified yet</span>{/if}
					</label>
				</li>
			{:else}
				<li class="text-sm text-subtle">No servers yet.</li>
			{/each}
		</ul>
	{/if}
	<p class="text-sm text-subtle">A server only receives an item after you verified its vault key under Servers.</p>
</fieldset>
