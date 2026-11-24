<script lang="ts">
	// Verified email and authenticator-app 2FA. Used for new-browser checks and vault lockout recovery.
	import { onMount } from 'svelte';
	import { ApiError, errMessage } from '$lib/api/client';
	import { accountSecurity, type AccountSecurity } from '$lib/api/pvault';
	import { toast } from '$lib/state/toast.svelte';
	import { copyText, downloadText, qrDataUrl } from '$lib/vault/util';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';

	let sec = $state<AccountSecurity | null>(null);
	let loadErr = $state('');

	// email
	let email = $state('');
	let emailSent = $state(false);
	let emailCode = $state('');
	let emailBusy = $state(false);
	let emailErr = $state('');
	let emailPassword = $state('');
	let totpPassword = $state('');

	// 2FA
	let enrol = $state<{ secret: string; uri: string; qr: string } | null>(null);
	let totpCode = $state('');
	let totpBusy = $state(false);
	let totpErr = $state('');
	let backup = $state<string[] | null>(null);
	let backupSaved = $state(false);
	let disabling = $state(false);
	let offCode = $state('');
	let offPassword = $state('');
	let offBusy = $state(false);
	let offErr = $state('');
	let regen = $state(false);
	let regenCode = $state('');
	let regenErr = $state('');

	async function load() {
		try {
			sec = await accountSecurity.get();
			if (!email) email = sec.email.address;
			loadErr = '';
		} catch (e) {
			loadErr = errMessage(e);
		}
	}
	onMount(() => void load());

	async function sendEmail() {
		emailErr = '';
		emailBusy = true;
		try {
			await accountSecurity.emailSet(email.trim(), emailPassword);
			emailSent = true;
			toast.ok('We sent a 6 digit code. Enter it below.');
		} catch (e) {
			emailErr = e instanceof ApiError && e.code === 'mailer_unavailable' ? 'Email is not set up on this Synus server, so codes cannot be sent.' : errMessage(e);
		} finally {
			emailBusy = false;
		}
	}
	async function verifyEmail() {
		emailErr = '';
		emailBusy = true;
		try {
			await accountSecurity.emailVerify(emailCode.trim());
			emailSent = false;
			emailCode = '';
			toast.ok('Email verified.');
			await load();
		} catch (e) {
			emailErr = errMessage(e);
		} finally {
			emailBusy = false;
		}
	}

	async function beginTotp() {
		totpErr = '';
		totpBusy = true;
		try {
			const r = await accountSecurity.totpBegin(totpPassword);
			enrol = { secret: r.secret, uri: r.otpauth_uri, qr: await qrDataUrl(r.otpauth_uri).catch(() => '') };
		} catch (e) {
			totpErr = errMessage(e);
		} finally {
			totpBusy = false;
		}
	}
	async function confirmTotp() {
		totpErr = '';
		totpBusy = true;
		try {
			const r = await accountSecurity.totpConfirm(totpCode.trim());
			backup = r.backup_codes;
			backupSaved = false;
			enrol = null;
			totpCode = '';
			await load();
		} catch (e) {
			totpErr = errMessage(e);
		} finally {
			totpBusy = false;
		}
	}
	async function regenerate() {
		regenErr = '';
		try {
			const r = await accountSecurity.backupCodesRegenerate(regenCode.trim());
			backup = r.backup_codes;
			backupSaved = false;
			regen = false;
			regenCode = '';
			await load();
		} catch (e) {
			regenErr = errMessage(e);
		}
	}
	async function disable() {
		offErr = '';
		offBusy = true;
		try {
			await accountSecurity.totpDisable({ code: offCode.trim(), password: offPassword });
			disabling = false;
			offCode = offPassword = '';
			toast.ok('Two-factor authentication turned off.');
			await load();
		} catch (e) {
			offErr = errMessage(e);
		} finally {
			offBusy = false;
		}
	}
	async function copyBackup() {
		toast.ok((await copyText((backup ?? []).join('\n'))) ? 'Backup codes copied.' : 'Could not copy.');
	}
</script>

<section class="mt-12" aria-labelledby="sec-account-h" data-testid="account-protection">
	<h3 id="sec-account-h" class="mb-1 text-label">Email and two-factor</h3>
	<p class="mb-4 max-w-xl text-sm text-muted">A verified email and an authenticator app let you confirm it is you on a new browser, and get back in if your vault ever locks itself.</p>
	{#if loadErr}<p class="text-sm text-danger" role="alert">{loadErr}</p>{/if}

	{#if sec}
		<div class="divide-y divide-border border-y border-border">
			<div class="py-4">
				<div class="mb-3 flex items-center gap-3">
					<p class="flex-1 text-label">Verified email</p>
					{#if sec.email.verified}<Badge tone="ok">Verified</Badge>{:else}<Badge tone="warn">Not verified</Badge>{/if}
				</div>
				{#if sec.email.verified && sec.email.address === email && !emailSent}
					<p class="text-sm text-muted">{sec.email.address}</p>
					<button type="button" class="mt-1 text-sm text-muted underline underline-offset-2 hover:text-fg" onclick={() => (email = '')}>Use a different address</button>
				{:else}
					<div class="flex max-w-xl flex-wrap items-end gap-3">
						<Input class="min-w-[14rem] flex-1" label="Email address" type="email" bind:value={email} autocomplete="email" />
						<Input class="min-w-[12rem] flex-1" label="Account password" type="password" bind:value={emailPassword} autocomplete="current-password" />
						<Button loading={emailBusy && !emailSent} onclick={sendEmail}>{emailSent ? 'Send again' : 'Send code'}</Button>
					</div>
					{#if !sec.mailer}<p class="mt-2 text-sm text-subtle">This Synus server cannot send email yet, so verification codes will not arrive.</p>{/if}
					{#if emailSent}
						<div class="mt-3 flex max-w-xl flex-wrap items-end gap-3">
							<Input class="min-w-[10rem] flex-1" label="Code from your email" bind:value={emailCode} mono placeholder="123456" autocomplete="off" />
							<Button variant="primary" loading={emailBusy} onclick={verifyEmail}>Verify</Button>
						</div>
					{/if}
				{/if}
				{#if emailErr}<p class="mt-2 text-sm text-danger" role="alert">{emailErr}</p>{/if}
			</div>

			<div class="py-4">
				<div class="mb-3 flex items-center gap-3">
					<p class="flex-1 text-label">Authenticator app (2FA)</p>
					{#if sec.totp}<Badge tone="ok">On</Badge>{:else}<Badge>Off</Badge>{/if}
				</div>
				{#if !sec.totp && !enrol}
					<div class="flex max-w-xl flex-wrap items-end gap-3">
						<Input class="min-w-[12rem] flex-1" label="Account password" type="password" bind:value={totpPassword} autocomplete="current-password" />
						<Button loading={totpBusy} onclick={beginTotp}>Turn on</Button>
					</div>
				{:else if enrol}
					<div class="flex max-w-xl flex-wrap items-start gap-5">
						<!-- QR codes need a light quiet zone to scan in both themes, so the white is explicit (not a theme token). -->
						{#if enrol.qr}<img src={enrol.qr} alt="QR code to add Synus to your authenticator app" width="144" height="144" class="rounded-md border border-border bg-[#fff]" />{/if}
						<div class="min-w-[14rem] flex-1 space-y-3">
							<p class="text-sm text-muted">Scan the code with your authenticator app, or enter this key:</p>
							<p class="break-all font-mono text-sm" style="letter-spacing:0" data-testid="totp-secret">{enrol.secret}</p>
							<Input label="6 digit code" bind:value={totpCode} mono placeholder="123456" autocomplete="off" />
							<div class="flex gap-2">
								<Button variant="primary" loading={totpBusy} onclick={confirmTotp}>Confirm</Button>
								<Button variant="ghost" onclick={() => (enrol = null)}>Cancel</Button>
							</div>
						</div>
					</div>
				{:else}
					<p class="mb-3 text-sm text-muted">{sec.backup_codes_left} backup code{sec.backup_codes_left === 1 ? '' : 's'} left.</p>
					<div class="flex flex-wrap gap-2">
						<Button size="sm" onclick={() => (regen = true)}>New backup codes</Button>
						<Button size="sm" variant="danger" onclick={() => (disabling = true)}>Turn off</Button>
					</div>
				{/if}
				{#if totpErr}<p class="mt-2 text-sm text-danger" role="alert">{totpErr}</p>{/if}
			</div>
		</div>
	{/if}
</section>

<Modal open={!!backup} title="Your backup codes" width="max-w-md" onclose={() => {}}>
	{#if backup}
		<div class="space-y-4">
			<p class="text-sm text-muted">Each code works once if you lose your authenticator app. They are shown only now.</p>
			<ul class="grid grid-cols-2 gap-2 font-mono text-sm" style="letter-spacing:0" data-testid="backup-codes">
				{#each backup as c (c)}<li class="rounded-md border border-border px-3 py-1.5 text-center">{c}</li>{/each}
			</ul>
			<div class="flex gap-2">
				<Button size="sm" onclick={copyBackup}>Copy</Button>
				<Button size="sm" onclick={() => downloadText('synus-backup-codes.txt', `Synus 2FA backup codes\n\n${(backup ?? []).join('\n')}\n`)}>Download</Button>
			</div>
			<label class="flex cursor-pointer items-center gap-2.5 text-sm"><input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={backupSaved} /> I saved these codes</label>
		</div>
	{/if}
	{#snippet footer()}
		<Button variant="primary" disabled={!backupSaved} onclick={() => (backup = null)}>Done</Button>
	{/snippet}
</Modal>

<Modal open={regen} title="New backup codes" width="max-w-md" onclose={() => (regen = false)}>
	<div class="space-y-3">
		<p class="text-sm text-muted">The old codes stop working. Enter a current code from your authenticator app.</p>
		<Input label="Authenticator code" bind:value={regenCode} mono placeholder="123456" autocomplete="off" error={regenErr || undefined} />
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (regen = false)}>Cancel</Button>
		<Button variant="primary" onclick={regenerate}>Generate</Button>
	{/snippet}
</Modal>

<Modal open={disabling} title="Turn off two-factor?" width="max-w-md" onclose={() => (disabling = false)}>
	<div class="space-y-3">
		<p class="text-sm text-muted">Enter a current code and your account password.</p>
		<Input label="Authenticator code" bind:value={offCode} mono placeholder="123456" autocomplete="off" />
		<Input label="Account password" type="password" bind:value={offPassword} autocomplete="current-password" />
		{#if offErr}<p class="text-sm text-danger" role="alert">{offErr}</p>{/if}
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (disabling = false)}>Cancel</Button>
		<Button variant="danger" loading={offBusy} onclick={disable}>Turn off</Button>
	{/snippet}
</Modal>
