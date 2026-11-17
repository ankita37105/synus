<script lang="ts">
	// "Load balancing": the user's model pools as cards, with create / edit / delete.
	import { onMount } from 'svelte';
	import { poolsApi, type Pool } from '$lib/api/pools';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Icon from '../Icon.svelte';
	import PoolCard from './PoolCard.svelte';
	import PoolEditor from './PoolEditor.svelte';
	import { poolsState } from './poolsState.svelte';

	let editor = $state<{ pool: Pool | null } | null>(null);
	let deleting = $state<Pool | null>(null);

	const keyCount = $derived(app.secrets.filter((s) => s.kind === 'model').length);

	onMount(() => {
		void poolsState.load();
		// health lives in memory on the hub: look again every few seconds while this is open
		const t = setInterval(() => void poolsState.refreshHealth(), 8000);
		return () => clearInterval(t);
	});

	async function remove() {
		const p = deleting;
		if (!p) return;
		try {
			await poolsApi.remove(p.id);
			poolsState.remove(p.id);
			await app.refreshModels().catch(() => {});
			toast.ok(`Group ${p.alias} deleted. Your keys are untouched.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

{#if !poolsState.unavailable}
	<section class="mt-12" aria-labelledby="models-lb" data-testid="models-pools">
		<div class="flex items-end justify-between gap-3">
			<h3 id="models-lb" class="text-label">Load balancing</h3>
			{#if poolsState.pools.length && keyCount > 0}
				<Button variant="secondary" size="sm" onclick={() => (editor = { pool: null })}><span data-testid="add-pool"><Icon name="plus" size={14} /> New group</span></Button>
			{/if}
		</div>
		<p class="mb-5 mt-1 max-w-xl text-sm text-muted">
			Group keys from several providers under one name. Synus spreads requests and switches automatically when one is rate-limited or down.
		</p>

		{#if !poolsState.loaded}
			<p class="text-sm text-subtle">Loading…</p>
		{:else if poolsState.error}
			<div class="flex flex-wrap items-center gap-3">
				<p class="text-sm text-danger" role="alert">{poolsState.error}</p>
				<Button variant="secondary" size="sm" onclick={() => void poolsState.load()}>Try again</Button>
			</div>
		{:else if poolsState.pools.length === 0}
			<div class="flex flex-col items-center rounded-lg border border-dashed border-border-strong px-6 py-8 text-center" data-testid="pools-empty">
				<span class="mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-border text-muted"><Icon name="layers" size={18} /></span>
				<p class="text-label">No groups yet</p>
				<p class="mt-1 max-w-sm text-sm text-muted">
					{keyCount === 0 ? 'Add a provider key above, then group it here.' : 'Put two or more keys in a group to keep chatting when one provider is busy.'}
				</p>
				{#if keyCount > 0}
					<div class="mt-4"><Button variant="primary" onclick={() => (editor = { pool: null })}><span data-testid="add-pool">Create a group</span></Button></div>
				{/if}
			</div>
		{:else}
			<div class="space-y-3" data-testid="pool-list">
				{#each poolsState.pools as p (p.id)}
					<PoolCard pool={p} onedit={() => (editor = { pool: p })} ondelete={() => (deleting = p)} />
				{/each}
			</div>
		{/if}
	</section>

	<PoolEditor open={!!editor} pool={editor?.pool ?? null} onclose={() => (editor = null)} />
	<ConfirmModal
		open={!!deleting}
		title="Delete group {deleting?.alias ?? ''}?"
		body="Chats that use this name will need another model. Your keys stay as they are."
		confirmLabel="Delete group"
		danger
		onconfirm={remove}
		onclose={() => (deleting = null)}
	/>
{/if}
