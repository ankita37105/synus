<script lang="ts">
	// Vault protection settings: unlock methods, trusted devices, recovery servers, auto-lock.
	import { onMount } from 'svelte';
	import { accountSecurity, pvault, type PvDevice, type PvKeywrap } from '$lib/api/pvault';
	import { ApiError, errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import { IDLE_CHOICES, vault } from '$lib/vault/vault.svelte';
	import { passkeysSupported } from '$lib/vault/passkey';
	import { MIN_PASSPHRASE } from '$lib/vault/crypto';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';
	import Select from '../Select.svelte';
	import HonestCopy from './HonestCopy.svelte';
	import RecoveryCodeBox from './RecoveryCodeBox.svelte';
	import RecoveryServers from './RecoveryServers.svelte';
	import StrengthMeter from './StrengthMeter.svelte';

	let wraps = $state<PvKeywrap[]>([]);
	let devices = $state<PvDevice[]>([]);
	let currentDevice = $state<string | undefined>(undefined);
	let loadErr = $state('');
	let opening = $state(false);
	let openErr = $state('');

	let pwModal = $state(false);
	let curPw = $state('');
	let newPw = $state('');
	let newPw2 = $state('');
	let pwBusy = $state(false);
	let pwErr = $state('');

	let recoveryCode = $state('');
	let confirmRecovery = $state(false);
	let passkeyName = $state('Passkey');
	let passkeyBusy = $state(false);
	let passkeyPassword = $state('');
	let removePassword = $state('');
	let passkeyMsg = $state('');
	let removingPasskey = $state<PvKeywrap | null>(null);
	let revoking = $state<PvDevice | null>(null);
	let forgetting = $state(false);

	const passkeys = $derived(wraps.filter((w) => w.kind === 'passkey'));
	const hasRecovery = $derived(wraps.some((w) => w.kind === 'recovery'));
	const idleOptions = IDLE_CHOICES.map((s) => ({ value: String(s), label: `${s / 60} minutes` }));
	let idle = $state(String(vault.idleSeconds));

	async function load() {
		loadErr = '';
		try {
			wraps = await pvault.keywraps();
			const d = await vault.devices();
			devices = d.list;
			currentDevice = d.current;
			await vault.refreshHub();
		} catch (e) {
			loadErr = errMessage(e);
		}
	}
	$effect(() => {
		if (vault.status === 'open') void load();
	});
	onMount(() => void vault.refresh());

	async function openNow() {
		openErr = '';
		opening = true;
		try {
			await vault.openTrusted();
		} catch (e) {
			openErr = errMessage(e);
		} finally {
			opening = false;
		}
	}

	async function changePw() {
		pwErr = '';
		if ([...newPw.normalize('NFKC')].length < MIN_PASSPHRASE) return void (pwErr = `Use at least ${MIN_PASSPHRASE} characters.`);
		if (newPw !== newPw2) return void (pwErr = 'The two passphrases do not match.');
		pwBusy = true;
		try {
			await vault.changePassphrase(curPw, newPw);
			toast.ok('Passphrase changed.');
			pwModal = false;
			curPw = newPw = newPw2 = '';
			await load();
		} catch (e) {
			pwErr = errMessage(e);
		} finally {
			pwBusy = false;
		}
	}
	async function regenerate() {
		try {
			recoveryCode = await vault.regenerateRecovery();
			confirmRecovery = false;
			await load();
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
	async function addPasskey() {
		passkeyBusy = true;
		passkeyMsg = '';
		try {
			const r = await vault.addPasskey(passkeyName.trim() || 'Passkey', passkeyPassword);
			passkeyMsg = r.vaultUnlock ? 'Passkey added.' : 'Added for sign-in checks only: this device cannot use it to unlock the vault.';
			await load();
		} catch (e) {
			passkeyMsg = errMessage(e);
		} finally {
			passkeyBusy = false;
		}
	}
	async function removePasskey() {
		const w = removingPasskey;
		if (!w) return;
		try {
			// The first delete attempt checks the password before anything changes;
			// 409 passkey_in_use means the vault wrap (or strict mode) must go first.
			const del = () => accountSecurity.deletePasskey(String(w.params.cred_id), removePassword);
			try {
				await del();
			} catch (e) {
				if (!(e instanceof ApiError) || e.status !== 409) throw e;
				if (vault.hub?.strict && passkeys.length <= 1) await pvault.setStrict(false);
				await pvault.deleteKeywrap(w.id);
				await del().catch((e2) => {
					if (e2 instanceof ApiError && e2.status === 403) throw e2;
				});
			}
			removePassword = '';
			toast.ok('Passkey removed.');
			removingPasskey = null;
			await load();
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
	async function toggleStrict() {
		try {
			await pvault.setStrict(!vault.hub?.strict);
			await vault.refreshHub();
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
	async function revoke() {
		const d = revoking;
		if (!d) return;
		try {
			await vault.revokeDevice(d.id);
			toast.ok('Device removed.');
			revoking = null;
			await load();
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
	async function forget() {
		forgetting = false;
		await vault.forgetThisDevice();
		toast.ok('This browser was forgotten. The vault is locked.');
	}
</script>

<section aria-labelledby="sec-vault-h" data-testid="security-vault">
	<h3 id="sec-vault-h" class="mb-1 text-label">Vault protection</h3>
	<p class="mb-4 max-w-xl text-sm text-muted">How your private vault can be opened, which browsers it trusts, and when it locks itself.</p>

	{#if vault.status === 'loading'}
		<p class="text-sm text-subtle">Loading…</p>
	{:else if vault.status === 'not_setup'}
		<p class="rounded-lg border border-dashed border-border px-4 py-5 text-sm text-muted">Your vault is not set up yet. Create it under Vault.</p>
	{:else if vault.status !== 'open'}
		<div class="rounded-lg border border-border px-4 py-5">
			<p class="text-sm text-muted">Open your vault to manage how it unlocks.</p>
			{#if vault.status === 'locked' && vault.trusted}
				<div class="mt-3"><Button variant="primary" loading={opening} onclick={openNow}>Open vault</Button></div>
			{:else}
				<p class="mt-1 text-sm text-subtle">Go to Vault to unlock it first.</p>
			{/if}
			{#if openErr}<p class="mt-2 text-sm text-danger" role="alert">{openErr}</p>{/if}
		</div>
	{:else}
		{#if loadErr}<p class="mb-3 text-sm text-danger" role="alert">{loadErr}</p>{/if}

		<h4 class="mt-2 text-sm font-medium text-fg">Unlock methods</h4>
		<ul class="mb-6 mt-2 divide-y divide-border border-y border-border" data-testid="unlock-methods">
			<li class="flex items-center gap-3 py-3.5">
				<div class="min-w-0 flex-1"><p class="text-label">Passphrase</p><p class="text-sm text-subtle">Argon2id stretched. Never leaves this browser.</p></div>
				<Button size="sm" onclick={() => (pwModal = true)}>Change</Button>
			</li>
			<li class="flex items-center gap-3 py-3.5">
				<div class="min-w-0 flex-1"><p class="text-label">Recovery code</p><p class="text-sm text-subtle">{hasRecovery ? 'Set. Making a new one replaces the old one.' : 'Not set.'}</p></div>
				<Button size="sm" onclick={() => (confirmRecovery = true)}>{hasRecovery ? 'Regenerate' : 'Create'}</Button>
			</li>
			{#each passkeys as w (w.id)}
				<li class="flex items-center gap-3 py-3.5">
					<div class="min-w-0 flex-1"><p class="truncate text-label">{w.label || 'Passkey'}</p><p class="text-sm text-subtle">Passkey{w.created_at ? ` · added ${ago(w.created_at)}` : ''}</p></div>
					<Button variant="ghost" size="sm" onclick={() => (removingPasskey = w)} label="Remove passkey {w.label || ''}">Remove</Button>
				</li>
			{/each}
		</ul>

		{#if passkeysSupported()}
			<div class="mb-8 flex max-w-xl flex-wrap items-end gap-3">
				<Input class="min-w-[12rem] flex-1" label="Add a passkey" bind:value={passkeyName} />
				<Input class="min-w-[12rem] flex-1" label="Account password" type="password" bind:value={passkeyPassword} autocomplete="current-password" />
				<Button loading={passkeyBusy} onclick={addPasskey}>Add passkey</Button>
			</div>
			{#if passkeyMsg}<p class="-mt-5 mb-6 text-sm text-muted" role="status">{passkeyMsg}</p>{/if}
		{/if}

		{#if passkeys.length}
			<label class="mb-8 flex max-w-xl cursor-pointer items-start gap-3">
				<input type="checkbox" class="mt-1 h-4 w-4 accent-[var(--accent)]" checked={!!vault.hub?.strict} onchange={toggleStrict} />
				<span class="text-sm"><span class="text-label">Strict mode</span><br /><span class="text-muted">Opening the vault also needs a passkey tap, even on a trusted browser.</span></span>
			</label>
		{/if}

		<h4 class="text-sm font-medium text-fg">Trusted devices</h4>
		<ul class="mb-3 mt-2 divide-y divide-border border-y border-border" data-testid="devices">
			{#each devices.filter((d) => !d.revoked_at) as d (d.id)}
				<li class="flex items-center gap-3 py-3.5">
					<div class="min-w-0 flex-1">
						<p class="truncate text-label">{d.name}{#if d.id === currentDevice}<span class="ml-2 rounded-full border border-border px-2 py-px text-xs font-medium text-muted">This browser</span>{/if}</p>
						<p class="text-sm text-subtle">{d.last_used_at ? `Last used ${ago(d.last_used_at)}` : `Added ${ago(d.created_at)}`}</p>
					</div>
					<Button variant="ghost" size="sm" onclick={() => (revoking = d)} label="Revoke {d.name}">Revoke</Button>
				</li>
			{:else}
				<li class="py-4 text-sm text-muted">No trusted devices.</li>
			{/each}
		</ul>
		{#if vault.trusted}
			<p class="mb-8 text-sm text-subtle">Forgetting this browser deletes its local key: <button type="button" class="underline underline-offset-2 hover:text-fg" onclick={() => (forgetting = true)}>Forget this browser</button></p>
		{/if}

		<h4 class="text-sm font-medium text-fg">Recovery servers</h4>
		<div class="mb-8 mt-2"><RecoveryServers onchange={load} /></div>

		<div class="mb-8 max-w-xs">
			<Select label="Lock the vault after inactivity" bind:value={idle} options={idleOptions} onchange={(v) => vault.setIdle(Number(v))} hint="Also locks when you press Lock. Takes effect right away." />
		</div>

		<HonestCopy />
	{/if}
</section>

<Modal open={pwModal} title="Change passphrase" width="max-w-md" onclose={() => (pwModal = false)}>
	<form class="space-y-4" onsubmit={(e) => { e.preventDefault(); void changePw(); }} autocomplete="off">
		<Input label="Current passphrase" type="password" bind:value={curPw} autocomplete="current-password" />
		<div class="space-y-2">
			<Input label="New passphrase" type="password" bind:value={newPw} autocomplete="new-password" />
			<StrengthMeter value={newPw} />
		</div>
		<Input label="Repeat new passphrase" type="password" bind:value={newPw2} autocomplete="new-password" />
		<p class="text-sm text-subtle">Your vault data is not re-encrypted: only the lock on its key changes.</p>
		{#if pwErr}<p class="text-sm text-danger" role="alert">{pwErr}</p>{/if}
		<button type="submit" class="hidden" aria-hidden="true" tabindex="-1">Change</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (pwModal = false)}>Cancel</Button>
		<Button variant="primary" loading={pwBusy} onclick={changePw}>Change passphrase</Button>
	{/snippet}
</Modal>

<Modal open={!!recoveryCode} title="Your new recovery code" width="max-w-md" onclose={() => {}}>
	<RecoveryCodeBox code={recoveryCode} onconfirm={() => (recoveryCode = '')} />
</Modal>

<ConfirmModal
	open={confirmRecovery}
	title="{hasRecovery ? 'Regenerate' : 'Create'} recovery code?"
	body={hasRecovery ? 'The current recovery code stops working. You will see the new one once.' : 'You will see the code once. Keep it safe.'}
	confirmLabel={hasRecovery ? 'Regenerate' : 'Create'}
	onconfirm={regenerate}
	onclose={() => (confirmRecovery = false)}
/>
<Modal open={!!removingPasskey} title="Remove this passkey?" width="max-w-md" onclose={() => (removingPasskey = null)}>
	<div class="space-y-3">
		<p class="text-sm text-muted">It can no longer open your vault or confirm sign-ins. Make sure you still have your passphrase or recovery code.</p>
		<Input label="Account password" type="password" bind:value={removePassword} autocomplete="current-password" />
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (removingPasskey = null)}>Cancel</Button>
		<Button variant="danger" onclick={removePasskey}>Remove</Button>
	{/snippet}
</Modal>
<ConfirmModal
	open={!!revoking}
	title="Revoke {revoking?.name ?? 'this device'}?"
	body={revoking?.id === currentDevice ? 'This browser will be forgotten and the vault locks. You will need to verify it again.' : 'That browser can no longer open your vault without being verified again.'}
	confirmLabel="Revoke"
	danger
	onconfirm={revoke}
	onclose={() => (revoking = null)}
/>
<ConfirmModal
	open={forgetting}
	title="Forget this browser?"
	body="Its local key is deleted and the vault locks. To open the vault here again you verify with an email or authenticator code and your passphrase."
	confirmLabel="Forget"
	danger
	onconfirm={forget}
	onclose={() => (forgetting = false)}
/>
