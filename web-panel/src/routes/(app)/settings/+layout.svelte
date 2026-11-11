<script lang="ts">
	import { page } from '$app/state';
	import SetupChecklist from '$lib/components/SetupChecklist.svelte';
	let { children } = $props();

	const tabs = [
		{ href: '/settings/models', label: 'Models' },
		{ href: '/settings/servers', label: 'Servers' },
		{ href: '/settings/connectors', label: 'Connectors' },
		{ href: '/settings/env', label: 'Env vault' },
		{ href: '/settings/permissions', label: 'Permissions' },
		{ href: '/settings/account', label: 'Account' }
	];
</script>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<h1 class="page-title mb-5">Settings</h1>
	<div class="mb-6 empty:hidden"><SetupChecklist /></div>
	<nav class="-mx-1 mb-9 flex gap-1 overflow-x-auto border-b border-border pb-px" aria-label="Settings">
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
	{@render children()}
</div>
