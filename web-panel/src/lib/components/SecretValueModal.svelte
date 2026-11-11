<script lang="ts">
	// Re-enter a secret's value to seal it for one or more servers: used to
	// "Add to this server" (hub can't re-encrypt) and to replace a stored value.
	// The envelope is rebuilt from the value typed here plus the secret's metadata, which is
	// shown so the user confirms exactly what the server will be told it is.
	import { api, errMessage, type EnvMeta, type ModelMeta, type Secret, type SynusNode } from '$lib/api';
	import { buildEnvelope, sealEnvelope, sealableNodes } from '$lib/crypto/seal';
	import { pins } from '$lib/state/pins.svelte';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from './Modal.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import SealNote from './SealNote.svelte';
	import NeedServerNotice from './NeedServerNotice.svelte';

	interface Props {
		secret: Secret | null;
		targets: SynusNode[];
		mode?: 'add' | 'replace';
		onclose: () => void;
	}
	let { secret, targets, mode = 'add', onclose }: Props = $props();

	let value = $state('');
	let username = $state('');
	let password = $state('');
	let extra = $state('');
	let busy = $state(false);
	let error = $state('');

	const nodes = $derived(sealableNodes(targets, pins.map));
	const details = $derived.by((): [string, string][] => {
		if (!secret) return [];
		if (secret.kind === 'model') {
			const m = secret.meta as ModelMeta;
			return [
				['Provider', m.provider],
				['Default model', m.default_model ?? '(provider default)'],
				['Base URL', m.base_url ?? '(provider default)']
			];
		}
		return [['Website', (secret.meta as EnvMeta).site_url]];
	});
	const names = $derived(nodes.map((n) => n.name).join(', '));

	function wipe() {
		value = '';
		username = '';
		password = '';
		extra = '';
	}
	function close() {
		wipe();
		error = '';
		onclose();
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!secret) return;
		error = '';
		if (secret.kind === 'model') {
			if (!value.trim()) return void (error = 'Paste your API key.');
		} else if (!username.trim() || !password) return void (error = 'Enter the username and password.');
		busy = true;
		try {
			const envelope =
				secret.kind === 'model'
					? buildEnvelope({ id: secret.id, label: secret.label, kind: 'model', meta: secret.meta as ModelMeta, value: value.trim() })
					: buildEnvelope({
							id: secret.id,
							label: secret.label,
							kind: 'env',
							meta: secret.meta as EnvMeta,
							value: { username: username.trim(), password, extra: extra.trim() }
						});
			const sealed = await sealEnvelope(envelope, nodes, pins.map);
			wipe();
			await api.updateSecret(secret.id, { sealed });
			await app.refreshSecrets();
			toast.ok(`Locked to ${names}.`);
			onclose();
		} catch (err) {
			error = errMessage(err);
		} finally {
			wipe();
			busy = false;
		}
	}
</script>

<Modal
	open={!!secret}
	title={mode === 'add' ? `Add “${secret?.label ?? ''}” to ${names || 'this server'}` : `Replace “${secret?.label ?? ''}”`}
	description="Synus never sees the value, so it has to be entered again for each new server."
	onclose={close}
	width="max-w-md"
>
	{#if nodes.length === 0}
		<NeedServerNotice />
	{:else if secret}
		<form id="secret-value-form" class="space-y-4 pb-2" onsubmit={submit} autocomplete="off">
			<dl class="divide-y divide-border rounded-lg border border-border text-sm" aria-label="What the server will be told">
				{#each details as [k, v] (k)}
					<div class="flex justify-between gap-4 px-3.5 py-2"><dt class="text-muted">{k}</dt><dd class="min-w-0 truncate font-mono text-xs leading-6" style="letter-spacing:0">{v}</dd></div>
				{/each}
			</dl>
			<p class="-mt-1 text-xs text-subtle">Check these details. They are sealed together with your value, so the server only trusts what you confirm here.</p>
			{#if secret.kind === 'model'}
				<Input label="API key" type="password" bind:value autocomplete="off" mono placeholder="Paste your key" />
			{:else}
				<Input label="Username" bind:value={username} autocomplete="off" />
				<Input label="Password" type="password" bind:value={password} autocomplete="new-password" />
				<Input label="Extra (optional)" bind:value={extra} autocomplete="off" />
			{/if}
			<SealNote />
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		</form>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={close}>Cancel</Button>
		{#if nodes.length}
			<Button type="submit" variant="primary" loading={busy} onclick={() => (document.getElementById('secret-value-form') as HTMLFormElement | null)?.requestSubmit()}>Encrypt and save</Button>
		{/if}
	{/snippet}
</Modal>
