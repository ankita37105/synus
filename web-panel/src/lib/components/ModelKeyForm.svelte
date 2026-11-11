<script lang="ts">
	// Add a BYOK model key. The key goes into a sealed envelope (id, provider, model,
	// base URL, key, timestamp) encrypted in the browser (crypto_box_seal) to each selected
	// VERIFIED node's pinned public key; only ciphertext is sent. The input is
	// cleared after submit and the value is never stored anywhere.
	import { api, errMessage, type ModelMeta, type Provider } from '$lib/api';
	import { buildEnvelope, newSecretId, sealEnvelope } from '$lib/crypto/seal';
	import { pins } from '$lib/state/pins.svelte';
	import { validateBaseUrl } from '$lib/util/url';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import Select from './Select.svelte';
	import NodePicker from './NodePicker.svelte';
	import NeedServerNotice from './NeedServerNotice.svelte';
	import SealNote from './SealNote.svelte';

	interface Props {
		onsaved?: () => void;
		/** hide the "Connect a server" button (already on that flow) */
		noAction?: boolean;
	}
	let { onsaved, noAction = false }: Props = $props();

	const providers: { value: Provider; label: string; model: string }[] = [
		{ value: 'anthropic', label: 'Anthropic', model: 'claude-sonnet-4-5' },
		{ value: 'openai', label: 'OpenAI', model: 'gpt-4.1' },
		{ value: 'openrouter', label: 'OpenRouter', model: 'anthropic/claude-sonnet-4.5' },
		{ value: 'google', label: 'Google', model: 'gemini-2.5-pro' },
		{ value: 'xai', label: 'xAI', model: 'grok-4' },
		{ value: 'groq', label: 'Groq', model: 'llama-3.3-70b-versatile' },
		{ value: 'deepseek', label: 'DeepSeek', model: 'deepseek-chat' },
		{ value: 'mistral', label: 'Mistral', model: 'mistral-large-latest' },
		{ value: 'custom', label: 'Custom (OpenAI-compatible)', model: 'your-model-name' }
	];

	const nodes = $derived(app.sealableNodes);
	let provider = $state<Provider>('anthropic');
	let label = $state('');
	let apiKey = $state('');
	let model = $state('');
	let baseUrl = $state('');
	let picked = $state<string[] | null>(null);
	let busy = $state(false);
	let error = $state('');

	const selected = $derived(picked ?? nodes.map((n) => n.id));
	const prov = $derived(providers.find((p) => p.value === provider) ?? providers[0]!);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		const targets = nodes.filter((n) => selected.includes(n.id));
		if (!apiKey.trim()) return void (error = 'Paste your API key.');
		const modelName = model.trim() || (provider === 'custom' ? '' : prov.model);
		if (!modelName) return void (error = 'Enter the model name to use by default.');
		if (provider === 'custom') {
			const bad = validateBaseUrl(baseUrl);
			if (bad) return void (error = bad);
		}
		if (targets.length === 0) return void (error = 'Select at least one server.');
		busy = true;
		try {
			const meta: ModelMeta = {
				provider,
				default_model: modelName,
				// only custom providers have a base URL; known providers use the node's built-in endpoint
				...(provider === 'custom' ? { base_url: baseUrl.trim() } : {})
			};
			const finalLabel = label.trim() || prov.label;
			const id = newSecretId();
			const sealed = await sealEnvelope(
				buildEnvelope({ id, label: finalLabel, kind: 'model', meta, value: apiKey.trim() }),
				targets,
				pins.map
			);
			apiKey = ''; // plaintext leaves memory as soon as it is sealed
			await api.createSecret({ id, kind: 'model', label: finalLabel, meta, sealed });
			await app.refreshAfterChange();
			toast.ok('Key saved and locked to your server.');
			label = '';
			model = '';
			baseUrl = '';
			onsaved?.();
		} catch (err) {
			error = errMessage(err);
		} finally {
			apiKey = '';
			busy = false;
		}
	}
</script>

{#if nodes.length === 0}
	<NeedServerNotice action={!noAction} />
{:else}
	<form class="space-y-4" onsubmit={submit} autocomplete="off">
		<div class="grid gap-4 sm:grid-cols-2">
			<Select label="Provider" bind:value={provider} options={providers.map((p) => ({ value: p.value, label: p.label }))} />
			<Input label="Label" bind:value={label} placeholder={prov.label} hint="Only the label is shown later." />
		</div>
		<Input label="API key" type="password" bind:value={apiKey} autocomplete="off" placeholder="Paste your key" mono />
		<div class="grid gap-4 sm:grid-cols-2">
			<Input label="Default model" bind:value={model} placeholder={prov.model} mono hint={provider === 'custom' ? undefined : 'Leave blank to use the suggestion.'} />
			{#if provider === 'custom'}
				<Input label="Base URL" bind:value={baseUrl} placeholder="https://api.example.com/v1" mono />
			{/if}
		</div>
		{#if nodes.length > 1}
			<NodePicker {nodes} {selected} onchange={(ids) => (picked = ids)} />
		{/if}
		<SealNote />
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		<Button type="submit" variant="primary" loading={busy}>Encrypt and save key</Button>
	</form>
{/if}
