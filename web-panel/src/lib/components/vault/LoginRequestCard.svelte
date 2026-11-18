<script lang="ts">
	// The agent needs a website login and the vault has none: a form in the chat. The login is created
	// like Settings → Vault → Add website login (scope: every server), then the agent is told only the new
	// item's id and name. The password and 2FA secret never go to the hub in the answer.
	import { onMount, tick } from 'svelte';
	import { api } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { live, type ApprovalRow } from '$lib/state/live.svelte';
	import { settings } from '$lib/state/settings.svelte';
	import { VaultError, type LoginPayload } from '$lib/vault/crypto';
	import { originFromInput } from '$lib/vault/encoding';
	import { labelTaken, uniqueLabel, type VaultItem } from '$lib/vault/items';
	import { defaultLoginLabel, hostOfOrigin, isLookalikeHost, loginAnswerText, SKIP_ANSWER, splitHost } from '$lib/vault/login-request';
	import { parseTotpSecret } from '$lib/vault/util';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import PasswordField from './PasswordField.svelte';
	import ReverifyCard from './ReverifyCard.svelte';
	import UnlockCard from './UnlockCard.svelte';

	interface Props {
		taskId: string;
		approval: ApprovalRow;
		compact?: boolean;
	}
	let { taskId, approval, compact = false }: Props = $props();

	const origin = $derived(approval.origin ?? '');
	const host = $derived(hostOfOrigin(origin));
	const parts = $derived(splitHost(host));
	const lookalike = $derived(isLookalikeHost(host));
	const pending = $derived(approval.status === 'pending');
	const unlocked = $derived(vault.status === 'open');

	let label = $state('');
	let labelTouched = $state(false);
	let username = $state('');
	let password = $state('');
	let totp = $state('');
	let showTotp = $state(false);
	let busy = $state<'save' | 'skip' | null>(null);
	let error = $state('');
	let saved = $state('');
	let region = $state<HTMLDivElement | null>(null);

	onMount(() => {
		// the vault state is only loaded once Settings → Vault was opened; load it here too
		if (vault.status === 'loading') void vault.refresh();
	});

	// prefill the name, made unique against the user's items as soon as the vault is open
	$effect(() => {
		if (labelTouched) return;
		const base = defaultLoginLabel(approval);
		label = unlocked ? uniqueLabel(vault.items, base) : base;
	});

	async function done(text: string) {
		await api.respond(taskId, { approval_id: approval.approval_id, decision: 'answer', text });
		live.markApproval(taskId, approval.approval_id, 'closed', { answer: text });
		await tick();
		region?.focus();
	}

	async function save() {
		if (busy || !unlocked) return;
		error = '';
		busy = 'save';
		let item: VaultItem;
		try {
			if (!password) throw new VaultError('bad_value', 'Enter the password.');
			const o = originFromInput(origin);
			const t = totp.trim();
			if (t) {
				try {
					parseTotpSecret(t);
				} catch {
					throw new VaultError('bad_totp', 'That 2FA secret is not valid. Paste the base32 key or the otpauth:// link.');
				}
			}
			const wanted = label.trim() || hostOfOrigin(o);
			const name = labelTaken(vault.items, wanted) ? uniqueLabel(vault.items, wanted) : wanted;
			const payload: LoginPayload = {
				v: 1,
				label: name,
				url: o,
				origins: [o],
				username: username.trim(),
				password,
				allowed_hosts: [new URL(o).hostname],
				notes: '',
				scope: 'all',
				keep_alive: true,
				...(t ? { totp_secret: t } : {})
			};
			item = await vault.save({ type: 'login', payload: payload as unknown as Record<string, unknown> });
		} catch (e) {
			error = e instanceof VaultError ? e.message : errMessage(e);
			busy = null;
			return;
		}
		// the login is stored: wipe the secrets from this form, then tell the agent which item to use
		password = '';
		totp = '';
		saved = item.label;
		try {
			await done(loginAnswerText(item.id, item.label));
		} catch (e) {
			error = `Your login is saved, but the answer did not reach your agent: ${errMessage(e)}`;
		} finally {
			busy = null;
		}
	}

	async function skip() {
		if (busy) return;
		error = '';
		busy = 'skip';
		try {
			await done(SKIP_ANSWER);
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = null;
		}
	}

	// after the answer was recorded (also when the page reloaded): what happened
	const outcome = $derived.by(() => {
		if (approval.answer === SKIP_ANSWER) return 'Skipped. Nothing was saved.';
		if (saved || approval.answer) return `Saved to your vault${saved ? ` as "${saved}"` : ''}`;
		return '';
	});
</script>

<div bind:this={region} tabindex="-1" class="outline-none" data-testid="login-request">
	{#if pending && !saved}
		<div class="mt-3 rounded-md border border-border-strong bg-bg px-3 py-2.5" data-testid="login-request-origin">
			<p class="text-xs text-subtle">This login is for the website</p>
			<p class="break-all text-lg" aria-label="Website {origin}"><span class="text-muted">{parts.rest}</span><strong class="font-semibold">{parts.domain}</strong></p>
			<p class="break-all text-xs text-subtle">{origin}</p>
			{#if lookalike}
				<p class="mt-1.5 text-sm text-danger" role="alert" data-testid="login-request-lookalike">Warning: this address uses special characters and may be imitating another website. Check it carefully before you save anything.</p>
			{/if}
		</div>
		{#if vault.status === 'reverify'}
			<div class="mt-3"><ReverifyCard /></div>
			<div class="mt-3"><Button variant="ghost" size="sm" disabled={busy !== null} loading={busy === 'skip'} onclick={skip}>Skip</Button></div>
		{:else if vault.status === 'locked' || vault.status === 'opening'}
			<p class="mt-3 text-sm text-muted">Unlock your vault to save this login. It is encrypted in this browser.</p>
			<div class="mt-3" data-testid="login-request-unlock"><UnlockCard /></div>
			<div class="mt-3"><Button variant="ghost" size="sm" disabled={busy !== null} loading={busy === 'skip'} onclick={skip}>Skip</Button></div>
		{:else if !unlocked}
			<p class="mt-3 text-sm text-muted" role={vault.status === 'error' ? 'alert' : undefined}>
				{vault.status === 'loading' ? 'Checking your vault…' : vault.status === 'error' ? vault.error || 'Could not load your vault.' : 'Set up your Private Vault to save this login.'}
			</p>
			<div class="mt-3 flex flex-wrap gap-2">
				{#if vault.status !== 'loading'}<Button variant="secondary" size="sm" onclick={() => settings.openSettings('vault')}>Open Vault settings</Button>{/if}
				<Button variant="ghost" size="sm" disabled={busy !== null} loading={busy === 'skip'} onclick={skip}>Skip</Button>
			</div>
		{:else}
			<form
				class="mt-3 space-y-3"
				autocomplete="off"
				aria-label="Save a login to your vault"
				onsubmit={(e) => {
					e.preventDefault();
					void save();
				}}
			>
				<div class="grid gap-3 {compact ? '' : 'sm:grid-cols-2'}">
					<Input label="Name" bind:value={label} oninput={() => (labelTouched = true)} placeholder="Proton (work)" />
					<Input label="Username or email" bind:value={username} autocomplete="off" />
				</div>
				<PasswordField label="Password" bind:value={password} generate autocomplete="new-password" />
				{#if showTotp}
					<PasswordField label="2FA secret (optional)" bind:value={totp} hint="The base32 key or otpauth:// link from the site." />
				{:else}
					<button type="button" class="text-sm text-muted underline underline-offset-2 hover:text-fg" aria-expanded="false" onclick={() => (showTotp = true)}>Add a 2FA secret (optional)</button>
				{/if}
				<p class="text-sm text-muted">Encrypted in this browser. Your agent only learns the name of the login, never the password.</p>
				{#if error}<p class="text-sm text-danger" role="alert" data-testid="login-request-error">{error}</p>{/if}
				<div class="flex flex-wrap gap-2">
					<Button variant="primary" size="sm" type="submit" loading={busy === 'save'} disabled={busy !== null || !password}>Save to vault</Button>
					<Button variant="secondary" size="sm" disabled={busy !== null} loading={busy === 'skip'} onclick={skip}>Skip</Button>
				</div>
			</form>
		{/if}
		{#if !unlocked && error}<p class="mt-2 text-sm text-danger" role="alert">{error}</p>{/if}
	{:else}
		<p class="mt-3 rounded-md border border-border bg-bg px-3 py-2 text-sm text-muted" role="status" data-testid="login-request-done">{outcome || 'Closed'}</p>
		{#if error}<p class="mt-2 text-sm text-danger" role="alert">{error}</p>{/if}
	{/if}
</div>
