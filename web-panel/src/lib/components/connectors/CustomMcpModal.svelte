<script lang="ts">
	// "Add custom MCP server": any hosted MCP server over https (Streamable HTTP or SSE).
	import { connectorsApi, errMessage, type Connector } from '$lib/api';
	import { validateMcpUrl } from '$lib/util/connectors';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Segmented from '../Segmented.svelte';

	interface Props {
		open: boolean;
		onclose: () => void;
		ondone: (c: Connector | null, authUrl?: string) => void;
	}
	let { open, onclose, ondone }: Props = $props();

	let label = $state('');
	let url = $state('');
	let auth = $state<'none' | 'bearer' | 'header' | 'oauth'>('none');
	let header = $state('');
	let secret = $state('');
	let busy = $state(false);
	let errs = $state<{ label?: string; url?: string; header?: string; secret?: string; form?: string }>({});

	$effect(() => {
		if (!open) {
			label = '';
			url = '';
			header = '';
			secret = '';
			auth = 'none';
			errs = {};
		}
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		const next: typeof errs = {};
		if (!label.trim()) next.label = 'Give this server a name.';
		const u = validateMcpUrl(url);
		if (u) next.url = u;
		if (auth === 'header' && !header.trim()) next.header = 'Enter the header name, for example X-API-Key.';
		if ((auth === 'bearer' || auth === 'header') && !secret.trim()) next.secret = auth === 'bearer' ? 'Enter the token.' : 'Enter the key.';
		errs = next;
		if (Object.keys(next).length) return;
		busy = true;
		const sent = secret.trim();
		secret = '';
		try {
			const r = await connectorsApi.addMcp({
				label: label.trim(),
				url: url.trim(),
				auth,
				...(auth === 'bearer' || auth === 'header' ? { secret: sent } : {}),
				...(auth === 'header' ? { header: header.trim() } : {})
			});
			if (r.auth_url) ondone(null, r.auth_url);
			else if (r.connector) ondone(r.connector);
		} catch (err) {
			errs = { form: errMessage(err) };
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	{open}
	title="Add a custom MCP server"
	description="Any hosted MCP server works. Synus connects to it from the cloud, so it has to be reachable over https."
	{onclose}
>
	<form id="custom-mcp-form" class="space-y-4" onsubmit={submit}>
		<Input label="Name" bind:value={label} placeholder="Notion, Linear, my tools…" autocomplete="off" error={errs.label ?? ''} hint="Its tools show up as name__tool." />
		<Input label="Server URL" type="url" bind:value={url} placeholder="https://mcp.example.com/mcp" autocomplete="off" mono error={errs.url ?? ''} />
		<div>
			<p class="label mb-2">Authentication</p>
			<Segmented
				label="Authentication"
				bind:value={auth}
				options={[
					{ value: 'none', label: 'None' },
					{ value: 'bearer', label: 'Bearer token' },
					{ value: 'header', label: 'Custom header' },
						{ value: 'oauth', label: 'Sign in (OAuth)' }
				]}
			/>
		</div>
		{#if auth === 'header'}
			<Input label="Header name" bind:value={header} placeholder="X-API-Key" autocomplete="off" mono error={errs.header ?? ''} />
		{/if}
		{#if auth === 'oauth'}
				<p class="text-sm text-muted">You will be sent to the server's sign-in page, then brought back here.</p>
			{/if}
			{#if auth === 'bearer' || auth === 'header'}
			<Input label={auth === 'bearer' ? 'Token' : 'Key'} type="password" bind:value={secret} autocomplete="off" mono error={errs.secret ?? ''} hint="Stored encrypted on Synus." />
		{/if}
		{#if errs.form}<p class="text-sm text-danger" role="alert">{errs.form}</p>{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} onclick={() => (document.getElementById('custom-mcp-form') as HTMLFormElement | null)?.requestSubmit()}>{auth === 'oauth' ? 'Continue to sign in' : 'Add server'}</Button>
	{/snippet}
</Modal>
