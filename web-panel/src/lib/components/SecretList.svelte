<script lang="ts">
	// List of stored secrets of one kind with replace / add-to-server / delete.
	import { api, type Secret, type SynusNode } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import SecretRow from './SecretRow.svelte';
	import SecretValueModal from './SecretValueModal.svelte';
	import ConfirmModal from './ConfirmModal.svelte';

	interface Props {
		kind: 'model' | 'env';
		empty: string;
	}
	let { kind, empty }: Props = $props();

	const list = $derived(app.secrets.filter((s) => s.kind === kind));
	let editing = $state<{ secret: Secret; targets: SynusNode[]; mode: 'add' | 'replace' } | null>(null);
	let deleting = $state<Secret | null>(null);

	function add(secret: Secret, nodeId: string) {
		const node = app.nodes.find((n) => n.id === nodeId);
		if (node) editing = { secret, targets: [node], mode: 'add' };
	}
	function replace(secret: Secret) {
		const targets = app.nodes.filter((n) => secret.nodes.includes(n.id));
		editing = { secret, targets, mode: 'replace' };
	}
	async function remove() {
		const s = deleting;
		if (!s) return;
		try {
			await api.deleteSecret(s.id);
			await app.refreshAfterChange();
			toast.ok(`${s.label} deleted from Synus and your servers.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

{#if list.length}
	<ul class="divide-y divide-border border-y border-border">
		{#each list as s (s.id)}
			<SecretRow secret={s} onadd={(id) => add(s, id)} onreplace={() => replace(s)} ondelete={() => (deleting = s)} />
		{/each}
	</ul>
{:else}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">{empty}</p>
{/if}

<SecretValueModal secret={editing?.secret ?? null} targets={editing?.targets ?? []} mode={editing?.mode ?? 'add'} onclose={() => (editing = null)} />

<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.label ?? 'this secret'}?"
	body="It is removed from Synus and deleted from every server that holds it. This can't be undone, but you can add it again."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
