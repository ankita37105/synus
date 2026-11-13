<script lang="ts">
	// Locked vault. A trusted browser opens with one tap (silent device-key handshake). Otherwise the
	// user proves it is them (email / authenticator), enters passphrase / recovery code / passkey, and
	// this browser is registered so next time it is one tap.
	import { errMessage } from '$lib/api/client';
	import { vault } from '$lib/vault/vault.svelte';
	import { passkeysSupported } from '$lib/vault/passkey';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';
	import Input from '../Input.svelte';
	import ProofForm from './ProofForm.svelte';

	let method = $state<'passphrase' | 'recovery'>('passphrase');
	let secret = $state('');
	let showOther = $state(false);
	let verified = $state(false);
	let error = $state('');
	let busy = $state(false);

	async function openSilent() {
		error = '';
		try {
			await vault.openTrusted();
		} catch (e) {
			error = errMessage(e);
			showOther = true;
		}
	}
	async function unlock(how: 'secret' | 'passkey') {
		error = '';
		busy = true;
		try {
			const enrolling = !vault.trusted;
			if (how === 'passkey') {
				if (enrolling) await vault.enrollWith({ passkey: true });
				else await vault.openWithPasskey();
			} else if (enrolling) {
				await vault.enrollWith(method === 'passphrase' ? { passphrase: secret } : { recoveryCode: secret });
			} else if (method === 'passphrase') await vault.openWithPassphrase(secret);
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
	{#if vault.trusted}
		<div class="rounded-xl border border-border px-6 py-10 text-center">
			<Icon name="lock" size={28} class="mx-auto mb-4 text-subtle" />
			<h3 class="text-lg font-medium">Your vault is locked</h3>
			<p class="mx-auto mb-6 mt-1.5 max-w-sm text-sm text-muted">This browser is trusted, so one tap opens it. Nothing is saved in readable form on this device.</p>
			<Button variant="primary" size="lg" loading={vault.status === 'opening' || vault.busy} onclick={openSilent}>Open vault</Button>
			{#if error}<p class="mt-4 text-sm text-danger" role="alert">{error}</p>{/if}
		</div>
		<button type="button" class="mt-4 text-sm text-muted underline underline-offset-2 hover:text-fg" aria-expanded={showOther} onclick={() => (showOther = !showOther)}>
			Use my passphrase, passkey or recovery code instead
		</button>
	{:else}
		<div class="rounded-xl border border-border px-6 py-8">
			<Icon name="shield" size={24} class="mb-3 text-subtle" />
			<h3 class="text-lg font-medium">Add this browser to your vault</h3>
			<p class="mt-1.5 text-sm text-muted">
				This browser is not trusted yet. First confirm it is you, then unlock with your passphrase, recovery code or passkey. After that it opens with one tap.
			</p>
			{#if !verified}
				<div class="mt-5"><ProofForm purpose="enroll" onverified={() => (verified = true)} /></div>
			{/if}
		</div>
	{/if}

	{#if (vault.trusted && showOther) || (!vault.trusted && verified)}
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
				<Button type="submit" variant="primary" loading={busy} disabled={!secret}>Unlock</Button>
				{#if passkeysSupported()}<Button loading={busy} onclick={() => unlock('passkey')}>Use passkey</Button>{/if}
				<button type="button" class="text-sm text-muted underline underline-offset-2 hover:text-fg" onclick={() => { method = method === 'passphrase' ? 'recovery' : 'passphrase'; secret = ''; }}>
					{method === 'passphrase' ? 'Use recovery code' : 'Use passphrase'}
				</button>
			</div>
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		</form>
	{/if}
</div>
