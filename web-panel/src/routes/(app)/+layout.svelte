<script lang="ts">
	import { goto } from '$app/navigation';
	import { fade, fly } from 'svelte/transition';
	import Sidebar from '$lib/components/Sidebar.svelte';
	import AnnouncementBanner from '$lib/components/AnnouncementBanner.svelte';
	import Icon from '$lib/components/Icon.svelte';

	let { children } = $props();
	let drawer = $state(false);

	// Cmd/Ctrl+K: new chat from anywhere.
	async function onkey(e: KeyboardEvent) {
		if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
			e.preventDefault();
			drawer = false;
			await goto('/chat');
			window.dispatchEvent(new CustomEvent('synus:new-chat'));
		}
		if (e.key === 'Escape') drawer = false;
	}
</script>

<svelte:window onkeydown={onkey} />

<div class="flex h-dvh flex-col overflow-hidden">
<AnnouncementBanner />
<div class="flex min-h-0 flex-1 overflow-hidden">
	<aside class="hidden w-sidebar shrink-0 border-r border-border md:block">
		<Sidebar />
	</aside>

	{#if drawer}
		<div class="fixed inset-0 z-40 md:hidden">
			<button
				type="button"
				aria-label="Close menu"
				class="absolute inset-0"
				style="background: var(--overlay)"
				onclick={() => (drawer = false)}
				transition:fade={{ duration: 150 }}
			></button>
			<aside
				class="absolute inset-y-0 left-0 w-[min(300px,85vw)] border-r border-border"
				transition:fly={{ x: -300, duration: 200, opacity: 1 }}
			>
				<Sidebar onnavigate={() => (drawer = false)} />
			</aside>
		</div>
	{/if}

	<div class="flex min-w-0 flex-1 flex-col">
		<header class="flex h-12 shrink-0 items-center justify-between border-b border-border px-2 md:hidden">
			<button
				type="button"
				class="pressable flex h-10 w-10 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="Open menu"
				onclick={() => (drawer = true)}><Icon name="menu" size={18} /></button
			>
			<a href="/chat" class="flex items-center gap-2" aria-label="Synus">
				<span class="h-2 w-2 rounded-full bg-accent"></span>
				<span class="text-[15px] font-semibold tracking-tight">Synus</span>
			</a>
			<a href="/chat" class="pressable flex h-10 w-10 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="New chat"><Icon name="compose" size={17} /></a>
		</header>
		<main class="min-h-0 flex-1 overflow-y-auto">
			{@render children()}
		</main>
	</div>
</div>
</div>
