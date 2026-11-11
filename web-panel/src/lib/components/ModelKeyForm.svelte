<script lang="ts">
	// Add a BYOK model key. Two ways to keep it:
	//
	// - "Use on Synus (no server needed)": the plain key goes to the hub over HTTPS and is stored
	//   encrypted there, so Synus can run your requests in the cloud. The field is cleared as soon
	//   as it is sent and the value is never stored in the browser.
	// - "Locked to my server": the key goes into a sealed envelope (id, provider, model, base URL,
	//   key, timestamp) encrypted in the browser (crypto_box_seal) to each selected VERIFIED node's
	//   pinned public key; only ciphertext is sent. Only offered when such a server exists.
	import { untrack } from 'svelte';
	import { api, errMessage, type ApiStyle, type KeyStorage, type ModelMeta, type Provider } from '$lib/api';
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
	import Icon from './Icon.svelte';

	interface Props {
		onsaved?: () => void;
		/** hide the "Connect a server" button (already on that flow) */
		noAction?: boolean;
	}
	let { onsaved, noAction = false }: Props = $props();

	const providers: { value: Provider; label: string; model: string; style: ApiStyle; sealed: boolean }[] = [
		{ value: 'anthropic', label: 'Anthropic', model: 'claude-sonnet-5-5', style: 'anthropic_messages', sealed: true },
		{ value: 'openai', label: 'OpenAI', model: 'gpt-4.1', style: 'openai_chat', sealed: true },
		{ value: 'openrouter', label: 'OpenRouter', model: 'anthropic/claude-sonnet-4.5', style: 'openai_chat', sealed: true },
		{ value: 'google', label: 'Google', model: 'gemini-2.5-pro', style: 'openai_chat', sealed: true },
		{ value: 'xai', label: 'xAI', model: 'grok-4', style: 'openai_chat', sealed: true },
		{ value: 'groq', label: 'Groq', model: 'llama-3.3-70b-versatile', style: 'openai_chat', sealed: true },
		{ value: 'deepseek', label: 'DeepSeek', model: 'deepseek-chat', style: 'openai_chat', sealed: true },
		{ value: 'mistral', label: 'Mistral', model: 'mistral-large-latest', style: 'openai_chat', sealed: true },
		{ value: 'together', label: 'Together', model: 'meta-llama/Llama-3.3-70B-Instruct-Turbo', style: 'openai_chat', sealed: false },
		{ value: 'fireworks', label: 'Fireworks', model: 'accounts/fireworks/models/llama-v3p3-70b-instruct', style: 'openai_chat', sealed: false },
		{ value: 'ollama', label: 'Ollama', model: 'llama3.2', style: 'openai_chat', sealed: false },
		{ value: 'custom', label: 'Custom (OpenAI-compatible)', model: 'your-model-name', style: 'openai_chat', sealed: true }
	];
	const styles: { value: ApiStyle; label: string }[] = [
		{ value: 'openai_chat', label: 'OpenAI Chat Completions' },
		{ value: 'openai_responses', label: 'OpenAI Responses' },
		{ value: 'anthropic_messages', label: 'Anthropic Messages' }
	];

	const nodes = $derived(app.sealableNodes);
	const canLock = $derived(nodes.length > 0);
	let storagePick = $state<KeyStorage | null>(null);
	// with a verified server the safer, older behaviour stays the default
	const storage = $derived<KeyStorage>(canLock ? (storagePick ?? 'node') : 'hub');
	const hub = $derived(storage === 'hub');

	let provider = $state<Provider>('anthropic');
	let label = $state('');
	let apiKey = $state('');
	let model = $state('');
	let baseUrl = $state('');
	let styleSel = $state<ApiStyle | null>(null);
	let picked = $state<string[] | null>(null);
	let busy = $state(false);
	let testing = $state(false);
	let error = $state('');
	let found = $state<string[]>([]);
	let testOk = $state(false);
	/** a key that was saved while testing; the next "Save key" updates it instead of adding another */
	let draftId = $state<string | null>(null);
	/** provider / base URL / API style as last saved with draftId */
	let savedSig = $state('');

	const selected = $derived(picked ?? nodes.map((n) => n.id));
	const available = $derived(hub ? providers : providers.filter((p) => p.sealed));
	const prov = $derived(providers.find((p) => p.value === provider) ?? providers[0]!);
	const style = $derived<ApiStyle>(styleSel ?? prov.style);
	const needsBase = $derived(provider === 'custom' || (hub && provider === 'ollama'));
	const sig = $derived(`${provider}|${hub && baseUrl.trim() ? baseUrl.trim() : ''}|${style}`);
	/** changing these on a key stored on Synus means the hub wants the key typed again (400 value_required) */
	const needKey = $derived(hub && !!draftId && sig !== savedSig && !apiKey.trim());

	// switching provider resets what depended on the old one
	let lastProvider = untrack(() => provider);
	$effect(() => {
		const p = provider;
		untrack(() => {
			if (p === lastProvider) return;
			lastProvider = p;
			styleSel = null;
			found = [];
			testOk = false;
		});
	});
	// a provider that cannot be locked to a server falls back when the user switches storage
	$effect(() => {
		if (!available.some((p) => p.value === provider)) untrack(() => (provider = 'anthropic'));
	});

	const KEY_AGAIN = 'You changed the provider, base URL or API style. Paste the API key again to save it.';

	function baseError(): string | null {
		if (!needsBase && !(hub && baseUrl.trim())) return null;
		return validateBaseUrl(baseUrl);
	}

	function hubMeta(modelName: string): ModelMeta {
		return {
			storage: 'hub',
			provider,
			api_style: style,
			default_model: modelName,
			...(baseUrl.trim() && (needsBase || hub) ? { base_url: baseUrl.trim() } : {})
		};
	}

	function resetForm() {
		label = '';
		model = '';
		baseUrl = '';
		found = [];
		testOk = false;
		draftId = null;
		savedSig = '';
		styleSel = null;
	}

	/** Checks the key. It has to be saved on Synus first (the test runs against a stored key). */
	async function test() {
		error = '';
		testOk = false;
		if (!draftId && !apiKey.trim()) return void (error = 'Paste your API key.');
		if (needKey) return void (error = KEY_AGAIN);
		const bad = baseError();
		if (bad) return void (error = bad);
		const modelName = model.trim() || (provider === 'custom' ? '' : prov.model);
		testing = true;
		try {
			const finalLabel = label.trim() || prov.label;
			let id = draftId;
			const value = apiKey.trim();
			if (!id) {
				id = newSecretId();
				const sent = value;
				apiKey = ''; // the field is cleared as soon as the value is on its way
				await api.createSecret({ id, kind: 'model', label: finalLabel, meta: hubMeta(modelName), value: sent });
				draftId = id;
				savedSig = sig;
			} else if (value) {
				const sent = value;
				apiKey = '';
				await api.updateSecret(id, { label: finalLabel, meta: hubMeta(modelName), value: sent });
			} else {
				await api.updateSecret(id, { label: finalLabel, meta: hubMeta(modelName) });
			}
			savedSig = sig;
			const r = await api.testSecret(id);
			if (!r.ok) {
				// do not leave a key that the provider refuses stored on Synus
				await api.deleteSecret(id).catch(() => {});
				draftId = null;
				found = [];
				return void (error = r.error || 'The provider did not accept this key.');
			}
			found = r.models ?? [];
			testOk = true;
			if (found.length && !found.includes(model.trim())) model = found[0] ?? model;
			await app.refreshAfterChange();
		} catch (err) {
			error = errMessage(err);
		} finally {
			apiKey = '';
			testing = false;
		}
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!apiKey.trim() && !(hub && draftId)) return void (error = 'Paste your API key.');
		if (needKey) return void (error = KEY_AGAIN);
		const modelName = model.trim() || (provider === 'custom' ? '' : prov.model);
		if (!modelName) return void (error = 'Enter the model name to use by default.');
		const bad = baseError();
		if (bad) return void (error = bad);
		const finalLabel = label.trim() || prov.label;

		if (hub) {
			busy = true;
			try {
				const value = apiKey.trim();
				apiKey = ''; // sent once over HTTPS, then gone from memory
				if (draftId) {
					await api.updateSecret(draftId, { label: finalLabel, meta: hubMeta(modelName), ...(value ? { value } : {}) });
				} else {
					await api.createSecret({ id: newSecretId(), kind: 'model', label: finalLabel, meta: hubMeta(modelName), value });
				}
				await app.refreshAfterChange();
				toast.ok('Key saved on Synus. You can start chatting, no server needed.');
				resetForm();
				onsaved?.();
			} catch (err) {
				error = errMessage(err);
			} finally {
				apiKey = '';
				busy = false;
			}
			return;
		}

		const targets = nodes.filter((n) => selected.includes(n.id));
		if (targets.length === 0) return void (error = 'Select at least one server.');
		busy = true;
		try {
			const meta: ModelMeta = {
				provider,
				default_model: modelName,
				// only custom providers have a base URL; known providers use the node's built-in endpoint
				...(provider === 'custom' ? { base_url: baseUrl.trim() } : {})
			};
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
			resetForm();
			onsaved?.();
		} catch (err) {
			error = errMessage(err);
		} finally {
			apiKey = '';
			busy = false;
		}
	}

	const needsVerify = $derived(app.unverifiedNodes.length > 0);
	const mismatch = $derived(app.mismatchedNodes.length > 0);
</script>

<form class="space-y-4" onsubmit={submit} autocomplete="off">
	<fieldset class="space-y-1.5">
		<legend class="label mb-1.5">Where to keep this key</legend>
		<div class="grid gap-2 sm:grid-cols-2" role="radiogroup" aria-label="Where to keep this key">
			<label class="pressable flex cursor-pointer items-start gap-3 rounded-md border px-3 py-2.5 {hub ? 'border-accent' : 'border-border hover:border-border-strong'}">
				<input type="radio" name="storage" class="mt-1 h-4 w-4 accent-[var(--accent)]" checked={hub} onchange={() => (storagePick = 'hub')} />
				<span class="min-w-0">
					<span class="block text-label font-normal">Use on Synus (no server needed)</span>
					<span class="block text-sm text-subtle">Stored encrypted on Synus. Works right away.</span>
				</span>
			</label>
			<label class="flex items-start gap-3 rounded-md border px-3 py-2.5 {canLock ? 'pressable cursor-pointer' : 'cursor-not-allowed opacity-50'} {canLock && !hub ? 'border-accent' : 'border-border'}">
				<input type="radio" name="storage" class="mt-1 h-4 w-4 accent-[var(--accent)]" checked={!hub} disabled={!canLock} onchange={() => (storagePick = 'node')} />
				<span class="min-w-0">
					<span class="block text-label font-normal">Locked to my server</span>
					<span class="block text-sm text-subtle">Only your own server can unlock it.</span>
				</span>
			</label>
		</div>
	</fieldset>

	<div class="grid gap-4 sm:grid-cols-2">
		<Select label="Provider" bind:value={provider} options={available.map((p) => ({ value: p.value, label: p.label }))} />
		<Input label="Label" bind:value={label} placeholder={prov.label} hint="Only the label is shown later." />
	</div>
	{#if hub}
		<Select
			label="API style"
			value={style}
			onchange={(v) => (styleSel = v as ApiStyle)}
			options={styles}
			hint="How Synus talks to the model. The default fits {prov.label}; change it for compatible gateways."
		/>
	{/if}
	<Input label="API key" type="password" bind:value={apiKey} autocomplete="off" placeholder={draftId ? 'Saved. Paste a new key to replace it' : 'Paste your key'} mono hint={needKey ? KEY_AGAIN : draftId ? 'Leave empty to keep the saved key.' : undefined} />
	<div class="grid gap-4 sm:grid-cols-2">
		<Input label="Default model" bind:value={model} placeholder={prov.model} mono hint={provider === 'custom' ? undefined : 'Leave blank to use the suggestion.'} />
		{#if needsBase}
			<Input label="Base URL" bind:value={baseUrl} placeholder={provider === 'ollama' ? 'https://ollama.example.com/v1' : 'https://api.example.com/v1'} mono hint={hub ? 'Must be reachable from Synus over https.' : undefined} />
		{/if}
	</div>

	{#if hub}
		<div class="flex flex-wrap items-center gap-3">
			<Button variant="secondary" size="sm" loading={testing} onclick={test}>Test key</Button>
			<span class="text-sm text-subtle">Saves the key on Synus, then lists the models it can use.</span>
		</div>
		{#if testOk}
			<div class="space-y-2" data-testid="key-test-ok">
				<p class="flex items-center gap-1.5 text-sm text-done"><Icon name="check" size={14} /> The key works.</p>
				{#if found.length}
					<Select label="Available models" value={model} onchange={(v) => (model = v)} options={found.map((m) => ({ value: m, label: m }))} hint="Pick the one to use by default." />
				{/if}
			</div>
		{/if}
	{:else if nodes.length > 1}
		<NodePicker {nodes} {selected} onchange={(ids) => (picked = ids)} />
	{/if}

	{#if hub}
		<p class="flex items-start gap-2 text-sm text-muted" data-testid="hub-note">
			<Icon name="lock" size={14} class="mt-[3px] text-subtle" />
			<span>
				Stored encrypted on Synus so it can run your requests. Prefer that only your own server can unlock it?
				{#if canLock}
					Choose “Locked to my server”.
				{:else}
					Connect a server and choose “Locked to my server”.
				{/if}
			</span>
		</p>
	{:else}
		<SealNote />
	{/if}
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="primary" loading={busy}>{hub ? 'Save key' : 'Encrypt and save key'}</Button>
</form>

{#if !canLock && (mismatch || needsVerify)}
	<div class="mt-5"><NeedServerNotice action={!noAction} /></div>
{:else if !canLock && !noAction}
	<p class="mt-4 text-sm text-subtle">
		Want a key only your own server can unlock? <a href="/settings/servers" class="text-accent hover:underline">Connect a server</a>.
	</p>
{/if}
