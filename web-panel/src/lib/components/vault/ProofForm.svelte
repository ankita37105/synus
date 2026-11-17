<script lang="ts">
	// Second proof after a lockout ("reverify") or for a new browser ("enroll"): email code and/or authenticator
	// code, or, when the account has neither, proof that you know your passphrase / recovery code.
	import { ApiError, errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';

	interface Props {
		purpose: 'reverify' | 'enroll';
		onverified?: () => void;
	}
	let { purpose, onverified }: Props = $props();

	const hasEmail = $derived(!!vault.hub?.has_email);
	const has2fa = $derived(!!vault.hub?.has_2fa);
	const stepup = $derived(!hasEmail && !has2fa);

	let sent = $state(false);
	let emailCode = $state('');
	let totpCode = $state('');
	let useBackup = $state(false);
	let secret = $state('');
	let useRecovery = $state(false);
	let busy = $state(false);
	let sending = $state(false);
	let error = $state('');

	async function send() {
		error = '';
		sending = true;
		try {
			await vault.sendProof(purpose, 'email');
			sent = true;
			toast.ok('We sent a 6 digit code to your verified email.');
		} catch (e) {
			error = e instanceof ApiError && e.code === 'mailer_unavailable' ? 'Email is not set up on this Synus server, so a code cannot be sent.' : errMessage(e);
		} finally {
			sending = false;
		}
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		busy = true;
		try {
			if (stepup) {
				await vault.stepupVerify(purpose, useRecovery ? { recoveryCode: secret } : { passphrase: secret });
			} else {
				if (hasEmail && !emailCode.trim()) throw new Error('Enter the code we emailed you.');
				if (has2fa && !totpCode.trim()) throw new Error('Enter the code from your authenticator app.');
				await vault.verifyProof(purpose, {
					...(hasEmail ? { email_code: emailCode.trim() } : {}),
					...(has2fa ? (useBackup ? { backup_code: totpCode.trim() } : { totp_code: totpCode.trim() }) : {})
				});
			}
			secret = '';
			emailCode = '';
			totpCode = '';
			onverified?.();
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<form class="space-y-4" onsubmit={submit} autocomplete="off" data-testid="proof-form">
	{#if stepup}
		<p class="text-sm text-muted">
			{#if !vault.hub?.mailer}This Synus server cannot send email codes, and your account has no authenticator app.{:else}Your account has no verified email or authenticator.{/if}
			Prove it is you with your {useRecovery ? 'recovery code' : 'vault passphrase'}.
		</p>
		<Input
			label={useRecovery ? 'Recovery code' : 'Vault passphrase'}
			type={useRecovery ? 'text' : 'password'}
			bind:value={secret}
			autocomplete={useRecovery ? 'off' : 'current-password'}
			mono={useRecovery}
		/>
		<button type="button" class="text-sm text-muted underline underline-offset-2 hover:text-fg" onclick={() => { useRecovery = !useRecovery; secret = ''; }}>
			{useRecovery ? 'Use my passphrase instead' : 'Use my recovery code instead'}
		</button>
	{:else}
		{#if hasEmail}
			<div class="space-y-2">
				<Button size="sm" loading={sending} onclick={send}>{sent ? 'Send a new code' : 'Email me a code'}</Button>
				<Input label="Email code" bind:value={emailCode} placeholder="123456" autocomplete="off" mono />
			</div>
		{/if}
		{#if has2fa}
			<div class="space-y-2">
				<Input label={useBackup ? 'Backup code' : 'Authenticator code'} bind:value={totpCode} placeholder={useBackup ? 'XXXXX-XXXXX' : '123456'} autocomplete="off" mono />
				<button type="button" class="text-sm text-muted underline underline-offset-2 hover:text-fg" onclick={() => { useBackup = !useBackup; totpCode = ''; }}>
					{useBackup ? 'Use my authenticator app instead' : 'Use a backup code instead'}
				</button>
			</div>
		{/if}
	{/if}
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="primary" loading={busy}>Verify</Button>
</form>
