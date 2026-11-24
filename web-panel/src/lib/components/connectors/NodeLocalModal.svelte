<script lang="ts">
	// node_local connectors run next to the agent on one of the user's servers. Synus stores the values
	// you enter encrypted and installs the server on the machine you pick.
	import { app } from '$lib/state/app.svelte';
	import { connectorsApi, errMessage, type CatalogEntry } from '$lib/api';
	import { safeUrl } from '$lib/util/steps';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Select from '../Select.svelte';
	import Icon from '../Icon.svelte';

	interface Props {
		entry: CatalogEntry | null;
		onclose: () => void;
		ondone?: (entry: CatalogEntry) => void;
	}
	let { entry, onclose, ondone }: Props = $props();

	const online = $derived(app.nodes.filter((n) => n.status === 'online'));
	let nodeId = $state('');
	let values = $state<Record<string, string>>({});
	let busy = $state(false);
	let formError = $state('');
	$effect(() => {
		if (entry && !online.some((n) => n.id === nodeId)) nodeId = online[0]?.id ?? '';
	});
	$effect(() => {
		values = entry ? Object.fromEntries((entry.env ?? []).map((v) => [v, ''])) : {};
		formError = '';
	});
	const docs = $derived(entry ? safeUrl(entry.docs_url) : null);
	const env = $derived(entry?.env ?? []);
	const isSecret = (name: string) => /KEY|TOKEN|SECRET|PASSWORD|PASS|CREDENTIAL/i.test(name);

	async function install() {
		if (!entry || !nodeId || busy) return;
		busy = true;
		formError = '';
		try {
			const sent = Object.fromEntries(Object.entries(values).filter(([, v]) => v.trim()).map(([k, v]) => [k, v.trim()]));
			await connectorsApi.connectCatalog(entry.id, { node_id: nodeId, env: sent });
			values = {};
			const done = entry;
			onclose();
			ondone?.(done);
		} catch (err) {
			formError = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal
	open={!!entry}
	title="Set up {entry?.name ?? ''} on your server"
	description="This connector is installed on your server next to your bots, so your data and keys stay there."
	{onclose}
>
	{#if entry}
		<div class="space-y-4">
			<p class="text-sm text-muted">{entry.description}</p>
			{#if entry.command}
				<div>
					<p class="label mb-1.5">Command</p>
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre class="overflow-x-auto rounded-md border border-border bg-surface px-3 py-2 font-mono text-[12.5px] text-muted" style="letter-spacing:0" tabindex="0" aria-label="Command">{entry.command}</pre>
				</div>
			{/if}
			{#if env.length}
				<div class="space-y-3" data-testid="node-local-env">
					{#each env as v (v)}
						<Input
							label={v}
							type={isSecret(v) ? 'password' : 'text'}
							value={values[v] ?? ''}
							oninput={(e) => (values[v] = (e.currentTarget as HTMLInputElement).value)}
							autocomplete="off"
							mono
						/>
					{/each}
					<p class="text-sm text-subtle">Stored encrypted. Leave a value empty if the server does not need it.</p>
				</div>
			{/if}
			{#if online.length}
				<Select
					label="Server"
					bind:value={nodeId}
					options={online.map((n) => ({ value: n.id, label: n.name }))}
					hint="Synus installs it on this server and your bots there can use it."
				/>
			{:else}
				<div class="rounded-lg border border-border bg-surface p-3.5 text-sm" data-testid="node-local-noserver">
					<p class="text-label">Connect a server first</p>
					<p class="mt-0.5 text-muted">This connector needs one of your own servers to run on. <a href="/servers" class="text-accent hover:underline" onclick={onclose}>Go to Servers</a>.</p>
				</div>
			{/if}
			{#if formError}<p class="text-sm text-danger" role="alert">{formError}</p>{/if}
			{#if docs}
				<a href={docs} target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1.5 text-sm text-accent hover:underline">
					<Icon name="link" size={13} /> Documentation <span class="sr-only">(opens in a new tab)</span>
				</a>
			{/if}
		</div>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} disabled={!nodeId} onclick={install}>Install on server</Button>
	{/snippet}
</Modal>
