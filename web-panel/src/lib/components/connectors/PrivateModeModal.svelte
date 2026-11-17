<script lang="ts">
	// Private (zero-knowledge) mode for one connector.
	//
	// enable: the browser makes a random 32 byte key and sends it once; the hub seals the connector under it and keeps
	//         the key in RAM for 15 minutes at most. Anyone without the key (an admin, a database dump, a hacked hub)
	//         cannot use the connector.
	// unlock: paste the key again to give the hub a fresh 15 minute lease.
	//
	// With an open Private Vault the key is a vault item (type connector_dek): it is made and stored there, servers that
	// are vault members can lease it, and unlock is one click. Without a vault you keep the key yourself (pasted-key
	// path); Synus cannot recover it.
	import { connectorsApi, errMessage, type Connector } from '$lib/api';
	import { newConnectorKey, validConnectorKey } from '$lib/util/connectors';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import { vault } from '$lib/vault/vault.svelte';
	import { connectorDekPayload, dekForHub, dekForVault, dekOf, findConnectorDek } from '$lib/vault/connector';

	interface Props {
		connector: Connector | null;
		mode: 'enable' | 'unlock';
		onclose: () => void;
		ondone: () => void;
	}
	let { connector, mode, onclose, ondone }: Props = $props();

	let key = $state('');
	let saved = $state(false);
	let busy = $state(false);
	let error = $state('');

	// Vault path: the vault is open (enable) and, for unlock, holds a usable key for this connector.
	const stored = $derived(connector && vault.isOpen ? findConnectorDek(vault.items, connector.id) : null);
	const viaVault = $derived(vault.isOpen && (mode === 'enable' || dekOf(stored) !== null));

	$effect(() => {
		if (connector) {
			key = mode === 'enable' ? newConnectorKey() : '';
			saved = false;
			error = '';
		}
	});

	async function copy() {
		try {
			await navigator.clipboard.writeText(key);
			toast.ok('Key copied.');
		} catch {
			toast.err('Could not copy. Select the key and copy it by hand.');
		}
	}

	async function go() {
		if (!connector) return;
		const fromVault = viaVault;
		let k = key.trim();
		if (fromVault && mode === 'unlock') k = dekForHub(dekOf(stored) ?? '');
		if (!validConnectorKey(k)) {
			error = 'That is not a valid key (base64 of 32 bytes).';
			return;
		}
		busy = true;
		error = '';
		let made: Awaited<ReturnType<typeof vault.save>> | null = null;
		try {
			if (mode === 'enable') {
				if (fromVault) {
					// Keep an existing key for this connector (re-enable); otherwise store the new one first so it is never lost.
					const have = dekOf(stored);
					if (have) k = dekForHub(have);
					else made = await vault.save({ type: 'connector_dek', payload: connectorDekPayload(vault.items, connector.id, connector.label, dekForVault(k)) });
				}
				await connectorsApi.privateEnable(connector.id, k);
			} else await connectorsApi.unlock(connector.id, k);
			toast.ok(mode === 'enable' ? `${connector.label} is private now.` : `${connector.label} unlocked for 15 minutes.`);
			key = '';
			ondone();
		} catch (e) {
			if (made) await vault.remove(made).catch(() => {});
			error = errMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	open={!!connector}
	title={mode === 'enable' ? `Make ${connector?.label ?? ''} private` : `Unlock ${connector?.label ?? ''}`}
	description={mode === 'enable'
		? 'Only you can unlock it. Not even a Synus admin can use this connector without your key.'
		: 'Give Synus the key for 15 minutes so your agents can use it.'}
	width="max-w-md"
	{onclose}
>
	<div data-testid="private-modal">
		{#if mode === 'enable'}
			{#if viaVault}
				<p class="mb-3 rounded-md border border-border bg-raised px-3 py-2 text-sm text-muted" data-testid="private-vault-note">
					The key will be saved in your Private Vault, so you can unlock this connector with one click and your servers can use it for scheduled jobs.
				</p>
			{:else}
				<p class="mb-3 rounded-md border border-border bg-raised px-3 py-2 text-sm text-muted" data-testid="private-preview-note">
					{vault.status === 'not_setup'
						? 'Set up your Private Vault to keep this key there. Until then, save this key somewhere safe (a password manager).'
						: 'Open your Private Vault to keep this key there. Until then, save this key somewhere safe (a password manager).'}
					Synus cannot recover it. If you lose it, disconnect and connect again.
				</p>
				<Input label="Your key" bind:value={key} mono autocomplete="off" hint="Shown once. It never leaves your browser except to be sent to Synus now." />
				<div class="mt-2"><Button variant="secondary" size="sm" onclick={copy}>Copy key</Button></div>
				<label class="mt-4 flex cursor-pointer items-center gap-3 text-sm">
					<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={saved} />
					I saved the key
				</label>
			{/if}
			<p class="mt-3 text-sm text-subtle">
				While locked, scheduled jobs that need this connector report "locked" instead of running.
			</p>
		{:else if viaVault}
			<p class="text-sm text-muted" data-testid="private-vault-unlock">Your key is in your Private Vault. Unlock to give Synus a 15 minute lease.</p>
		{:else}
			<Input label="Your key" type="password" bind:value={key} mono autocomplete="off" placeholder="Paste the key you saved" />
		{/if}
		{#if error}<p class="mt-3 text-sm text-danger" role="alert">{error}</p>{/if}
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} disabled={viaVault ? false : mode === 'enable' ? !saved : key.trim() === ''} onclick={go}>
			{mode === 'enable' ? 'Make private' : 'Unlock'}
		</Button>
	{/snippet}
</Modal>
