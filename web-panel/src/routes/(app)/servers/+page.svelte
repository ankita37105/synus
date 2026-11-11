<script lang="ts">
	import { api, type Secret, type SynusNode } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ServerCard from '$lib/components/ServerCard.svelte';
	import AddServerModal from '$lib/components/AddServerModal.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import SecretValueModal from '$lib/components/SecretValueModal.svelte';

	let adding = $state(false);
	let removing = $state<SynusNode | null>(null);
	let addSecret = $state<{ secret: Secret; node: SynusNode } | null>(null);

	async function remove() {
		const n = removing;
		if (!n) return;
		try {
			await api.deleteNode(n.id);
			pins.unpin(n.id);
			await app.refreshAfterChange();
			toast.ok(`${n.name} removed. Synus uninstalls itself if the server is online.`);
			removing = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<svelte:head><title>Servers · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-4xl px-5 py-10 sm:px-8">
	<PageHeader title="Servers" subtitle="The computers your agent works on. Each one runs its own copy of the agent.">
		{#snippet actions()}
			<Button variant="primary" onclick={() => (adding = true)}><Icon name="plus" size={16} /> Add server</Button>
		{/snippet}
	</PageHeader>

	{#if !app.dataLoaded}
		<div class="flex justify-center py-20 text-subtle"><Spinner size={18} /></div>
	{:else if app.nodes.length === 0}
		<div class="rounded-xl border border-dashed border-border-strong">
			<EmptyState icon="server" title="No servers yet" body="Connect a Linux VPS and Synus installs the agent for you. You keep root; we never see your keys.">
				<Button variant="primary" onclick={() => (adding = true)}>Add your first server</Button>
			</EmptyState>
		</div>
	{:else}
		<div class="grid gap-4 md:grid-cols-2">
			{#each app.nodes as n (n.id)}
				<ServerCard node={n} onremove={() => (removing = n)} onaddsecret={(s) => (addSecret = { secret: s, node: n })} />
			{/each}
		</div>
	{/if}
</div>

<AddServerModal open={adding} onclose={() => (adding = false)} />

<ConfirmModal
	open={!!removing}
	title="Remove {removing?.name ?? 'server'}?"
	body="Your agent stops working there and Synus uninstalls itself from the server if it's online. Keys stored for this server are deleted from it. Files the agent created are left untouched."
	confirmLabel="Remove server"
	danger
	onconfirm={remove}
	onclose={() => (removing = null)}
/>

<SecretValueModal
	secret={addSecret?.secret ?? null}
	targets={addSecret ? [addSecret.node] : []}
	mode="add"
	onclose={() => (addSecret = null)}
/>
