<script lang="ts">
	// The servers list + add/verify/remove flows. Shared by /servers and Settings > Servers.
	interface Props {
		/** inside Settings: smaller heading, no page padding */
		embedded?: boolean;
	}
	let { embedded = false }: Props = $props();

	import { api, type Secret, type SynusNode } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import PageHeader from './PageHeader.svelte';
	import Button from './Button.svelte';
	import Icon from './Icon.svelte';
	import EmptyState from './EmptyState.svelte';
	import Spinner from './Spinner.svelte';
	import ServerCard from './ServerCard.svelte';
	import AddServerModal from './AddServerModal.svelte';
	import ConfirmModal from './ConfirmModal.svelte';
	import SecretValueModal from './SecretValueModal.svelte';

	let adding = $state(false);
	let removing = $state<SynusNode | null>(null);
	let addSecret = $state<{ secret: Secret; node: SynusNode } | null>(null);
	let redo = $state<{ node: SynusNode; kind: 'retry' | 'repair' } | null>(null);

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

{#if embedded}
	<div class="mb-6 flex flex-wrap items-end justify-between gap-4">
		<div class="min-w-0">
			<h2 class="text-label">Servers</h2>
			<p class="mt-1 max-w-xl text-sm text-muted">
				The computers your bots work on. Add as many as you like; “Auto” picks the best available one for each task.
			</p>
		</div>
		<Button variant="primary" onclick={() => (adding = true)}><Icon name="plus" size={16} /> Add server</Button>
	</div>
{:else}
	<PageHeader title="Servers" subtitle="The computers your bots work on. Each one runs its own copy of the Synus agent.">
		{#snippet actions()}
			<Button variant="primary" onclick={() => (adding = true)}><Icon name="plus" size={16} /> Add server</Button>
		{/snippet}
	</PageHeader>
{/if}

	{#if !app.dataLoaded}
		<div class="flex justify-center py-20 text-subtle"><Spinner size={18} /></div>
	{:else if app.nodes.length === 0}
		<div class="rounded-xl border border-dashed border-border-strong">
			<EmptyState icon="server" title="No servers yet" body="Connect a Linux VPS and Synus installs the Synus agent for you. You keep root; we never see your keys.">
				<Button variant="primary" onclick={() => (adding = true)}>Add your first server</Button>
			</EmptyState>
		</div>
	{:else}
		<div class="grid gap-4 {embedded ? '' : 'md:grid-cols-2'}">
			{#each app.nodes as n (n.id)}
				<ServerCard node={n} onremove={() => (removing = n)} onaddsecret={(s) => (addSecret = { secret: s, node: n })} onretry={(kind) => (redo = { node: n, kind })} />
			{/each}
		</div>
{/if}

<AddServerModal open={adding} onclose={() => (adding = false)} />
<AddServerModal open={!!redo} target={redo} onclose={() => (redo = null)} />

<ConfirmModal
	open={!!removing}
	title="Remove {removing?.name ?? 'server'}?"
	body="Your bots stop working there and Synus uninstalls itself from the server if it's online. Keys stored for this server are deleted from it. Files your bots created are left untouched."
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
