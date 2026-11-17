<script lang="ts">
	// First-time vault setup: passphrase, recovery code (shown once), optional passkey, optional recovery servers.
	import { errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import { MIN_PASSPHRASE } from '$lib/vault/crypto';
	import { passkeysSupported } from '$lib/vault/passkey';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';
	import Input from '../Input.svelte';
	import HonestCopy from './HonestCopy.svelte';
	import RecoveryCodeBox from './RecoveryCodeBox.svelte';
	import RecoveryServers from './RecoveryServers.svelte';
	import StrengthMeter from './StrengthMeter.svelte';

	let pass = $state('');
	let again = $state('');
	let busy = $state(false);
	let error = $state('');
	let passkeyName = $state('This device passkey');
	let passkeyBusy = $state(false);
	let passkeyPassword = $state('');
	let passkeyMsg = $state('');

	const inWizard = $derived(vault.wizard);
	const len = $derived([...pass.normalize('NFKC')].length);
	const valid = $derived(len >= MIN_PASSPHRASE && pass === again);

	async function create(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (len < MIN_PASSPHRASE) return void (error = `Use at least ${MIN_PASSPHRASE} characters.`);
		if (pass !== again) return void (error = 'The two passphrases do not match.');
		busy = true;
		try {
			await vault.setup(pass);
			pass = '';
			again = '';
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
	async function addPasskey() {
		passkeyBusy = true;
		passkeyMsg = '';
		try {
			const r = await vault.addPasskey(passkeyName.trim() || 'Passkey', passkeyPassword);
			if (r.vaultUnlock) {
				toast.ok('Passkey added.');
				vault.wizardStep = 'servers';
			} else passkeyMsg = 'This passkey was added for sign-in checks only: your device does not support unlocking a vault with it. You can still use your passphrase.';
		} catch (e) {
			passkeyMsg = errMessage(e);
		} finally {
			passkeyBusy = false;
		}
	}
</script>

<div class="max-w-xl" data-testid="vault-setup">
	{#if !inWizard}
		<h3 class="text-lg font-medium">Set up your private vault</h3>
		<p class="mb-5 mt-1.5 text-sm text-muted">Store website logins and API keys that your agent can use but you, and nobody else, can read. Pick a passphrase to lock it.</p>
		<HonestCopy />
		<form class="mt-6 space-y-4" onsubmit={create} autocomplete="off">
			<div class="space-y-2">
				<Input label="Vault passphrase" type="password" bind:value={pass} autocomplete="new-password" hint="At least {MIN_PASSPHRASE} characters. A few random words work well." />
				<StrengthMeter value={pass} />
			</div>
			<Input label="Repeat passphrase" type="password" bind:value={again} autocomplete="new-password" error={again && pass !== again ? 'Does not match.' : undefined} />
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<Button type="submit" variant="primary" loading={busy} disabled={!valid}>{busy ? 'Securing your vault…' : 'Create vault'}</Button>
			{#if busy}<p class="text-sm text-subtle">This takes a few seconds on purpose: it makes guessing your passphrase very slow.</p>{/if}
		</form>
	{:else if vault.wizardStep === 'recovery'}
		<h3 class="text-lg font-medium">Save your recovery code</h3>
		<p class="mb-5 mt-1.5 text-sm text-muted">If you forget your passphrase, this code is how you get back in. We cannot show it again.</p>
		<RecoveryCodeBox code={vault.pendingRecovery} onconfirm={() => { vault.pendingRecovery = ''; vault.wizardStep = passkeysSupported() ? 'passkey' : 'servers'; }} />
	{:else if vault.wizardStep === 'passkey'}
		<h3 class="text-lg font-medium">Add a passkey (optional)</h3>
		<p class="mb-5 mt-1.5 text-sm text-muted">Open your vault with your fingerprint, face or security key instead of typing the passphrase. Not every device supports this.</p>
		<div class="space-y-4">
			<Input label="Name" bind:value={passkeyName} />
			<Input label="Account password" type="password" bind:value={passkeyPassword} autocomplete="current-password" />
			{#if passkeyMsg}<p class="text-sm text-muted" role="status">{passkeyMsg}</p>{/if}
			<div class="flex gap-3">
				<Button variant="primary" loading={passkeyBusy} onclick={addPasskey}><Icon name="key" size={15} /> Add passkey</Button>
				<Button variant="ghost" onclick={() => (vault.wizardStep = 'servers')}>Skip</Button>
			</div>
		</div>
	{:else}
		<h3 class="text-lg font-medium">Recovery servers (optional)</h3>
		<div class="mt-3"><RecoveryServers /></div>
		<div class="mt-6"><Button variant="primary" onclick={() => { vault.finishWizard(); toast.ok('Your vault is ready.'); }}>Finish</Button></div>
	{/if}
</div>
