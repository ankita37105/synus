<script lang="ts">
	// Private (zero-knowledge) mode for one connector.
	//
	// enable: the browser makes a random 32 byte key and sends it once; the hub seals the connector under it and keeps
	//         the key in RAM for 15 minutes at most. Anyone without the key (an admin, a database dump, a hacked hub)
	//         cannot use the connector.
	// unlock: paste the key again to give the hub a fresh 15 minute lease.
	//
	// PREVIEW: the key is meant to live in your Private Vault (item type connector_dek) so unlocking is one click.
	// Until that integration lands you keep the key yourself; Synus cannot recover it.
	import { connectorsApi, errMessage, type Connector } from '$lib/api';
	import { newConnectorKey, validConnectorKey } from '$lib/util/connectors';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';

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
		if (!validConnectorKey(key)) {
			error = 'That is not a valid key (base64 of 32 bytes).';
			return;
		}
		busy = true;
		error = '';
		try {
			if (mode === 'enable') await connectorsApi.privateEnable(connector.id, key.trim());
			else await connectorsApi.unlock(connector.id, key.trim());
			toast.ok(mode === 'enable' ? `${connector.label} is private now.` : `${connector.label} unlocked for 15 minutes.`);
			key = '';
			ondone();
		} catch (e) {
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
			<p class="mb-3 rounded-md border border-border bg-raised px-3 py-2 text-sm text-muted" data-testid="private-preview-note">
				Preview: Private Vault integration is coming. Until then, save this key somewhere safe (a password manager). Synus cannot recover it. If you lose it, disconnect and connect again.
			</p>
			<Input label="Your key" bind:value={key} mono autocomplete="off" hint="Shown once. It never leaves your browser except to be sent to Synus now." />
			<div class="mt-2"><Button variant="secondary" size="sm" onclick={copy}>Copy key</Button></div>
			<label class="mt-4 flex cursor-pointer items-center gap-3 text-sm">
				<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={saved} />
				I saved the key
			</label>
			<p class="mt-3 text-sm text-subtle">
				While locked, scheduled jobs that need this connector report "locked" instead of running.
			</p>
		{:else}
			<Input label="Your key" type="password" bind:value={key} mono autocomplete="off" placeholder="Paste the key you saved" />
		{/if}
		{#if error}<p class="mt-3 text-sm text-danger" role="alert">{error}</p>{/if}
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} disabled={mode === 'enable' ? !saved : key.trim() === ''} onclick={go}>
			{mode === 'enable' ? 'Make private' : 'Unlock'}
		</Button>
	{/snippet}
</Modal>
