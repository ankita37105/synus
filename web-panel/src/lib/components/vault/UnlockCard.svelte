<script lang="ts">
	// One-time open. A signed-in account opens its vault by itself (the hub keeps the key). This card only shows when
	// that cannot happen yet: the account has no hub-held key and this browser has no saved key either. Open the vault
	// once with the passphrase, recovery code or a passkey and every signed-in browser opens without a prompt after that.
	import { errMessage } from '$lib/api/client';
	import { vault } from '$lib/vault/vault.svelte';
	import { passkeysSupported } from '$lib/vault/passkey';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Icon from '../Icon.svelte';
	import Input from '../Input.svelte';

	let method = $state<'passphrase' | 'recovery'>('passphrase');
	let secret = $state('');
	let error = $state('');
	let busy = $state(false);
	let confirmFresh = $state(false);
	let oldItems = $state(0);

	async function askFresh() {
		error = '';
		oldItems = await vault.countOldItems().catch(() => 0);
		confirmFresh = true;
	}
	async function startFresh() {
		try {
			await vault.startFreshVault();
			confirmFresh = false;
		} catch (e) {
			confirmFresh = false;
			error = errMessage(e);
		}
	}

	async function unlock(how: 'secret' | 'passkey') {
		error = '';
		busy = true;
		try {
			if (how === 'passkey') await vault.openWithPasskey();
			else if (method === 'passphrase') await vault.openWithPassphrase(secret);
			else await vault.openWithRecoveryCode(secret);
			secret = '';
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<div class="max-w-xl" data-testid="vault-locked">
	<div class="rounded-xl border border-border px-6 py-8">
		<Icon name="shield" size={24} class="mb-3 text-subtle" />
		<h3 class="text-lg font-medium">Open your vault once</h3>
		<p class="mt-1.5 text-sm text-muted">Open your vault once on this account — after that it opens automatically whenever you're signed in.</p>
	</div>

	<form class="mt-5 space-y-4" onsubmit={(e) => { e.preventDefault(); void unlock('secret'); }} data-testid="vault-unlock-form" autocomplete="off">
		<Input
			label={method === 'passphrase' ? 'Vault passphrase' : 'Recovery code'}
			type={method === 'passphrase' ? 'password' : 'text'}
			bind:value={secret}
			autocomplete={method === 'passphrase' ? 'current-password' : 'off'}
			mono={method === 'recovery'}
			hint={method === 'passphrase' ? 'Opening takes a few seconds on purpose.' : undefined}
		/>
		<div class="flex flex-wrap items-center gap-3">
			<Button type="submit" variant="primary" loading={busy || vault.status === 'opening'} disabled={!secret}>Open vault</Button>
			{#if passkeysSupported()}<Button loading={busy} onclick={() => unlock('passkey')}>Use passkey</Button>{/if}
			<button type="button" class="text-sm text-muted underline underline-offset-2 hover:text-fg" onclick={() => { method = method === 'passphrase' ? 'recovery' : 'passphrase'; secret = ''; }}>
				{method === 'passphrase' ? 'Use recovery code' : 'Use passphrase'}
			</button>
		</div>
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	</form>

	<p class="mt-6 text-sm text-subtle">
		No passphrase or recovery code any more?
		<button type="button" class="underline underline-offset-2 hover:text-fg" data-testid="vault-start-fresh" onclick={askFresh}>Start a fresh vault</button>
	</p>
	<ConfirmModal
		open={confirmFresh}
		title="Start a fresh vault?"
		body={`Your old vault items can't be opened without its passphrase. Start a fresh vault that opens whenever you're signed in? The old encrypted items (${oldItems}) are deleted. Logins already given to your servers stay on those servers.`}
		confirmLabel="Delete old items and start fresh"
		danger
		onconfirm={startFresh}
		onclose={() => (confirmFresh = false)}
	/>
</div>
