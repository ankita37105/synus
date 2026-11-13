<script lang="ts">
	// Managing the agent on one server: tabs for skills, model and approvals, tools, chat apps,
	// memory and sessions. Everything goes through the hub's agent proxy ($lib/api).
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	let { children } = $props();

	const id = $derived(page.params.id ?? '');
	const node = $derived(app.nodes.find((n) => n.id === id));
	const tabs = $derived([
		{ href: `/servers/${id}/agent/skills`, label: 'Skills' },
		{ href: `/servers/${id}/agent/model`, label: 'Model & approvals' },
		{ href: `/servers/${id}/agent/tools`, label: 'Tools' },
		{ href: `/servers/${id}/agent/chat-apps`, label: 'Chat apps' },
		{ href: `/servers/${id}/agent/memory`, label: 'Memory' },
		{ href: `/servers/${id}/agent/sessions`, label: 'Sessions' }
	]);
</script>

<svelte:head><title>Agent{node ? ` on ${node.name}` : ''} · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	{#if !node}
		<EmptyState icon="server" title="Server not found" body="It may have been removed.">
			<Button href="/servers" variant="secondary" size="sm">All servers</Button>
		</EmptyState>
	{:else}
		<a href="/servers" class="pressable mb-3 inline-flex items-center gap-1 text-sm text-muted hover:text-fg">
			<Icon name="chevron-right" size={14} class="rotate-180" /> Servers
		</a>
		<div class="mb-5 flex flex-wrap items-center gap-3">
			<h1 class="page-title">Agent on {node.name}</h1>
			<span data-testid="agent-node-status">
				<Badge tone={node.status === 'online' ? 'ok' : node.status === 'error' ? 'err' : 'warn'}>{node.status === 'online' ? 'Online' : node.status === 'offline' ? 'Offline' : node.status === 'updating' ? 'Updating' : node.status === 'installing' ? 'Installing' : node.status === 'error' ? 'Error' : 'Not verified'}</Badge>
			</span>
		</div>
		<nav class="-mx-1 mb-9 flex gap-1 overflow-x-auto border-b border-border pb-px" aria-label="Agent">
			{#each tabs as t (t.href)}
				{@const active = page.url.pathname === t.href}
				<a
					href={t.href}
					aria-current={active ? 'page' : undefined}
					class="pressable relative whitespace-nowrap px-3 pb-3 pt-1 text-label {active ? 'text-fg' : 'text-muted hover:text-fg'}"
				>
					{t.label}
					{#if active}<span class="absolute inset-x-3 -bottom-px h-[2px] rounded-full bg-fg"></span>{/if}
				</a>
			{/each}
		</nav>
		{#key id}{@render children()}{/key}
	{/if}
</div>
