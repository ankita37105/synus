<script lang="ts">
	// List of stored secrets of one kind with replace / add-to-server / delete.
	import { api, type ModelMeta, type Secret, type SynusNode } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import SecretRow from './SecretRow.svelte';
	import SecretValueModal from './SecretValueModal.svelte';
	import HubKeyModal from './HubKeyModal.svelte';
	import ConfirmModal from './ConfirmModal.svelte';

	interface Props {
		kind: 'model' | 'env';
		empty: string;
	}
	let { kind, empty }: Props = $props();

	const list = $derived(app.secrets.filter((s) => s.kind === kind));
	let editing = $state<{ secret: Secret; targets: SynusNode[]; mode: 'add' | 'replace' } | null>(null);
	let deleting = $state<Secret | null>(null);
	let hubEditing = $state<Secret | null>(null);
	let testingId = $state('');
	const onHub = (s: Secret) => s.kind === 'model' && (s.meta as ModelMeta).storage === 'hub';

	async function test(s: Secret) {
		testingId = s.id;
		try {
			const r = await api.testSecret(s.id);
			if (r.ok) toast.ok(r.models?.length ? `${s.label} works. ${r.models.length} models available.` : `${s.label} works.`);
			else toast.warn(r.error || 'The provider did not accept this key.');
			await app.refreshModels().catch(() => {});
		} catch (e) {
			toast.err(e);
		} finally {
			testingId = '';
		}
	}

	function add(secret: Secret, nodeId: string) {
		const node = app.nodes.find((n) => n.id === nodeId);
		if (node) editing = { secret, targets: [node], mode: 'add' };
	}
	function replace(secret: Secret) {
		if (onHub(secret)) return void (hubEditing = secret);
		const targets = app.nodes.filter((n) => secret.nodes.includes(n.id));
		editing = { secret, targets, mode: 'replace' };
	}
	async function remove() {
		const s = deleting;
		if (!s) return;
		try {
			await api.deleteSecret(s.id);
			await app.refreshAfterChange();
			toast.ok(onHub(s) ? `${s.label} deleted from Synus.` : `${s.label} deleted from Synus and your servers.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

{#if list.length}
	<ul class="divide-y divide-border border-y border-border">
		{#each list as s (s.id)}
			<SecretRow secret={s} onadd={(id) => add(s, id)} onreplace={() => replace(s)} ondelete={() => (deleting = s)} ontest={() => test(s)} testing={testingId === s.id} />
		{/each}
	</ul>
{:else}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">{empty}</p>
{/if}

<SecretValueModal secret={editing?.secret ?? null} targets={editing?.targets ?? []} mode={editing?.mode ?? 'add'} onclose={() => (editing = null)} />

<HubKeyModal secret={hubEditing} onclose={() => (hubEditing = null)} />

<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.label ?? 'this secret'}?"
	body={deleting && onHub(deleting)
		? "It is removed from Synus. This can't be undone, but you can add it again."
		: "It is removed from Synus and deleted from every server that holds it. This can't be undone, but you can add it again."}
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
