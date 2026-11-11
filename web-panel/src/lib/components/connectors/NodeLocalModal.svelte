<script lang="ts">
	// node_local connectors run next to the agent on one of the user's servers; Synus never sees their secrets.
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { prefill } from '$lib/state/prefill';
	import { safeUrl } from '$lib/util/steps';
	import type { CatalogEntry } from '$lib/api';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Select from '../Select.svelte';
	import Icon from '../Icon.svelte';

	interface Props {
		entry: CatalogEntry | null;
		onclose: () => void;
	}
	let { entry, onclose }: Props = $props();

	const online = $derived(app.nodes.filter((n) => n.status === 'online'));
	let nodeId = $state('');
	$effect(() => {
		if (entry && !online.some((n) => n.id === nodeId)) nodeId = online[0]?.id ?? '';
	});
	const docs = $derived(entry ? safeUrl(entry.docs_url) : null);
	const env = $derived(entry?.env ?? []);

	async function ask() {
		if (!entry || !nodeId) return;
		prefs.serverId = nodeId;
		prefs.save();
		const cmd = entry.command ? ` using \`${entry.command}\`` : '';
		const vars = env.length ? ` It needs these environment variables: ${env.join(', ')}.` : '';
		prefill.set(`Set up the ${entry.name} MCP server on this server${cmd} and add it to your MCP config.${vars}`);
		onclose();
		await goto('/chat');
	}
</script>

<Modal
	open={!!entry}
	title="{entry?.name ?? ''} runs on your server"
	description="This connector is installed next to your agent, so your data and keys stay on your server."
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
				<div>
					<p class="label mb-1.5">Needs these environment variables</p>
					<ul class="flex flex-wrap gap-1.5" aria-label="Required environment variables" data-testid="node-local-env">
						{#each env as v (v)}<li class="rounded-sm border border-border px-2 py-0.5 font-mono text-xs text-muted" style="letter-spacing:0">{v}</li>{/each}
					</ul>
					<p class="mt-2 text-sm text-subtle">
						Add them in the <a href="/settings/env" class="text-accent hover:underline" onclick={onclose}>Env vault</a>. Each value is encrypted so only your server can read it.
					</p>
				</div>
			{/if}
			{#if online.length}
				<Select
					label="Server"
					bind:value={nodeId}
					options={online.map((n) => ({ value: n.id, label: n.name }))}
					hint="Your agent on this server installs and uses it."
				/>
			{:else}
				<div class="rounded-lg border border-border bg-surface p-3.5 text-sm" data-testid="node-local-noserver">
					<p class="text-label">Connect a server first</p>
					<p class="mt-0.5 text-muted">This connector needs one of your own servers to run on. <a href="/servers" class="text-accent hover:underline" onclick={onclose}>Go to Servers</a>.</p>
				</div>
			{/if}
			{#if docs}
				<a href={docs} target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1.5 text-sm text-accent hover:underline">
					<Icon name="link" size={13} /> Documentation <span class="sr-only">(opens in a new tab)</span>
				</a>
			{/if}
		</div>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Close</Button>
		<Button variant="primary" disabled={!nodeId} onclick={ask}>Ask my agent to set it up</Button>
	{/snippet}
</Modal>
