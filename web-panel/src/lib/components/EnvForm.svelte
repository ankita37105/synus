<script lang="ts">
	// Add a website login to the Env vault. Username/password (+ optional extra) are
	// sealed in the browser inside an envelope (with the site URL and a secret id) to each
	// selected VERIFIED node's pinned key; only ciphertext is sent.
	import { api, errMessage, type EnvMeta } from '$lib/api';
	import { buildEnvelope, newSecretId, sealEnvelope } from '$lib/crypto/seal';
	import { pins } from '$lib/state/pins.svelte';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import NodePicker from './NodePicker.svelte';
	import NeedServerNotice from './NeedServerNotice.svelte';
	import SealNote from './SealNote.svelte';

	interface Props {
		onsaved?: () => void;
	}
	let { onsaved }: Props = $props();

	const nodes = $derived(app.sealableNodes);
	let label = $state('');
	let siteUrl = $state('');
	let username = $state('');
	let password = $state('');
	let extra = $state('');
	let note = $state('');
	let picked = $state<string[] | null>(null);
	let busy = $state(false);
	let error = $state('');
	const selected = $derived(picked ?? nodes.map((n) => n.id));

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		const targets = nodes.filter((n) => selected.includes(n.id));
		if (!siteUrl.trim()) return void (error = 'Enter the website address.');
		if (!username.trim() || !password) return void (error = 'Enter the username and password.');
		if (targets.length === 0) return void (error = 'Select at least one server.');
		busy = true;
		try {
			const meta: EnvMeta = { site_url: siteUrl.trim(), ...(note.trim() ? { note: note.trim() } : {}) };
			let host = siteUrl.trim();
			try {
				host = new URL(/^https?:\/\//.test(host) ? host : `https://${host}`).hostname;
			} catch {
				/* keep raw */
			}
			const finalLabel = label.trim() || host;
			const id = newSecretId();
			const sealed = await sealEnvelope(
				buildEnvelope({
					id,
					label: finalLabel,
					kind: 'env',
					meta,
					value: { username: username.trim(), password, extra: extra.trim() }
				}),
				targets,
				pins.map
			);
			username = '';
			password = '';
			extra = '';
			await api.createSecret({ id, kind: 'env', label: finalLabel, meta, sealed });
			await app.refreshSecrets();
			toast.ok('Login saved and locked to your server.');
			label = '';
			siteUrl = '';
			note = '';
			onsaved?.();
		} catch (err) {
			error = errMessage(err);
		} finally {
			username = '';
			password = '';
			extra = '';
			busy = false;
		}
	}
</script>

{#if nodes.length === 0}
	<NeedServerNotice />
{:else}
	<form class="space-y-4" onsubmit={submit} autocomplete="off">
		<div class="grid gap-4 sm:grid-cols-2">
			<Input label="Website" bind:value={siteUrl} placeholder="https://github.com" />
			<Input label="Label" bind:value={label} placeholder="GitHub (personal)" hint="Only this and the website are shown later." />
		</div>
		<div class="grid gap-4 sm:grid-cols-2">
			<Input label="Username" bind:value={username} autocomplete="off" />
			<Input label="Password" type="password" bind:value={password} autocomplete="new-password" />
		</div>
		<Input label="Extra (optional)" bind:value={extra} placeholder="2FA backup code, API token, security answer" autocomplete="off" />
		<Input label="Note for the agent (optional)" bind:value={note} placeholder="Use only for publishing releases" />
		{#if nodes.length > 1}
			<NodePicker {nodes} {selected} onchange={(ids) => (picked = ids)} />
		{/if}
		<SealNote />
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		<Button type="submit" variant="primary" loading={busy}>Encrypt and save login</Button>
	</form>
{/if}
