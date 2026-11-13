<script lang="ts">
	// The user's model keys grouped by provider (OpenAI, Anthropic, ...). Replace / delete / test live here.
	import { api, type ModelMeta, type Secret, type SynusNode } from '$lib/api';
	import { groupByProvider } from '$lib/api/pools';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import ProviderCard from './ProviderCard.svelte';
	import { poolsState } from './poolsState.svelte';
	import SecretValueModal from '../SecretValueModal.svelte';
	import HubKeyModal from '../HubKeyModal.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';

	interface Props {
		empty?: string;
	}
	let { empty = 'No provider keys yet. Add one below to start chatting.' }: Props = $props();

	const groups = $derived(groupByProvider(app.secrets));
	let editing = $state<{ secret: Secret; targets: SynusNode[]; mode: 'add' | 'replace' } | null>(null);
	let deleting = $state<Secret | null>(null);
	let hubEditing = $state<Secret | null>(null);
	let testingId = $state('');
	const onHub = (s: Secret) => (s.meta as ModelMeta).storage === 'hub';

	async function test(s: Secret) {
		testingId = s.id;
		try {
			const r = await api.testSecret(s.id);
			if (r.ok) toast.ok(r.models?.length ? `${s.label} works. ${r.models.length} models available.` : `${s.label} works.`);
			else toast.warn(r.error || 'The provider did not accept this key.');
			await app.refreshModels().catch(() => {});
			await poolsState.refreshHealth().catch(() => {});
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
		editing = { secret, targets: app.nodes.filter((n) => secret.nodes.includes(n.id)), mode: 'replace' };
	}
	async function remove() {
		const s = deleting;
		if (!s) return;
		try {
			await api.deleteSecret(s.id);
			await app.refreshAfterChange();
			await poolsState.load(); // the key's members left their groups
			toast.ok(onHub(s) ? `${s.label} deleted from Synus.` : `${s.label} deleted from Synus and your servers.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
	const inPools = $derived(deleting ? poolsState.poolsUsing(deleting.id).map((p) => p.alias) : []);
</script>

{#if groups.length}
	<div class="space-y-6" data-testid="provider-list">
		{#each groups as g (g.provider)}
			<div>
				<h4 class="eyebrow mb-1" data-testid="provider-group">{g.label}</h4>
				<ul class="divide-y divide-border border-y border-border">
					{#each g.keys as s (s.id)}
						<ProviderCard
							secret={s}
							pools={poolsState.poolsUsing(s.id).map((p) => p.alias)}
							authFailed={poolsState.authFailed(s.id)}
							onadd={(id) => add(s, id)}
							onreplace={() => replace(s)}
							ondelete={() => (deleting = s)}
							ontest={() => test(s)}
							testing={testingId === s.id}
						/>
					{/each}
				</ul>
			</div>
		{/each}
	</div>
{:else}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">{empty}</p>
{/if}

<SecretValueModal secret={editing?.secret ?? null} targets={editing?.targets ?? []} mode={editing?.mode ?? 'add'} onclose={() => (editing = null)} />
<HubKeyModal secret={hubEditing} onclose={() => (hubEditing = null)} />
<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.label ?? 'this key'}?"
	body={(deleting && onHub(deleting)
		? "It is removed from Synus. This can't be undone, but you can add it again."
		: "It is removed from Synus and deleted from every server that holds it. This can't be undone, but you can add it again.") +
		(inPools.length ? ` It also leaves the load-balancing group${inPools.length > 1 ? 's' : ''} ${inPools.join(', ')}.` : '')}
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
