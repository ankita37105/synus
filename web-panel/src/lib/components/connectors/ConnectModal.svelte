<script lang="ts">
	// Connect dialog for catalog entries that need input: an API key (remote_key) and/or values for
	// the <placeholders> of a per-tenant URL (url_template). The key is stored encrypted on the hub.
	import { connectorsApi, errMessage, type CatalogEntry } from '$lib/api';
	import { placeholderLabel, urlPlaceholders, validatePlaceholder } from '$lib/util/connectors';
	import { safeUrl } from '$lib/util/steps';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Icon from '../Icon.svelte';

	interface Props {
		entry: CatalogEntry | null;
		onclose: () => void;
		/** `authUrl` is set for remote_oauth entries: the page sends the browser there */
		ondone: (entry: CatalogEntry, authUrl?: string) => void;
	}
	let { entry, onclose, ondone }: Props = $props();

	let secret = $state('');
	let params = $state<Record<string, string>>({});
	let busy = $state(false);
	let errs = $state<Record<string, string>>({});
	let formError = $state('');

	const needsKey = $derived(entry?.kind === 'remote_key');
	const placeholders = $derived(entry ? urlPlaceholders(entry) : []);
	const docs = $derived(entry ? safeUrl(entry.docs_url) : null);

	$effect(() => {
		if (entry) {
			params = Object.fromEntries(urlPlaceholders(entry).map((n) => [n, '']));
		} else {
			secret = '';
			params = {};
			errs = {};
			formError = '';
		}
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!entry) return;
		const next: Record<string, string> = {};
		for (const name of placeholders) {
			const err = validatePlaceholder(placeholderLabel(name), params[name] ?? '');
			if (err) next[name] = err;
		}
		if (needsKey && !secret.trim()) next.__secret = 'Enter your API key.';
		errs = next;
		formError = '';
		if (Object.keys(next).length) return;
		busy = true;
		const sent = secret.trim();
		secret = ''; // cleared as soon as it is sent
		try {
			const body: { secret?: string; params?: Record<string, string> } = {};
			if (needsKey) body.secret = sent;
			if (placeholders.length)
				body.params = Object.fromEntries(placeholders.map((n) => [n, (params[n] ?? '').trim()]));
			const r = await connectorsApi.connectCatalog(entry.id, body);
			ondone(entry, r.auth_url);
		} catch (err) {
			formError = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	open={!!entry}
	title={needsKey ? `Connect ${entry?.name ?? ''}` : `Set up ${entry?.name ?? ''}`}
	description={needsKey
		? `Synus stores your key encrypted and only sends it to ${entry?.name ?? 'this service'}.`
		: 'Tell Synus where your instance lives, then sign in.'}
	width="max-w-md"
	{onclose}
>
	<form id="connect-form" class="space-y-4" onsubmit={submit}>
		{#each placeholders as name (name)}
			<Input
				label={placeholderLabel(name)}
				value={params[name] ?? ''}
				oninput={(e) => (params[name] = (e.currentTarget as HTMLInputElement).value)}
				autocomplete="off"
				mono
				error={errs[name] ?? ''}
				hint={entry?.mcp_url ? `Fills in ${entry.mcp_url}` : undefined}
			/>
		{/each}
		{#if needsKey}
			<Input
				label="API key"
				type="password"
				bind:value={secret}
				autocomplete="off"
				mono
				error={errs.__secret ?? ''}
				hint={entry?.key_label || (entry?.auth_header ? `Sent in the ${entry.auth_header} header.` : undefined)}
			/>
		{/if}
		{#if formError}<p class="text-sm text-danger" role="alert">{formError}</p>{/if}
		{#if docs}
			<a href={docs} target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1.5 text-sm text-accent hover:underline">
				<Icon name="link" size={13} /> {needsKey ? 'Where do I find this key?' : 'Setup guide'} <span class="sr-only">(opens in a new tab)</span>
			</a>
		{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} onclick={() => (document.getElementById('connect-form') as HTMLFormElement | null)?.requestSubmit()}>{needsKey ? 'Connect' : 'Continue'}</Button>
	{/snippet}
</Modal>
