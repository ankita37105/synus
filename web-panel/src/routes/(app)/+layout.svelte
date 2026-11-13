<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { fade, fly } from 'svelte/transition';
	import { dur, focusables, trapTab } from '$lib/util/a11y';
	import Sidebar from '$lib/components/Sidebar.svelte';
	import AnnouncementBanner from '$lib/components/AnnouncementBanner.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import SettingsOverlay from '$lib/components/settings/SettingsOverlay.svelte';
	import { settingsLinkClick, settingsShortcut } from '$lib/state/settings.svelte';

	let { children } = $props();
	let drawer = $state(false);
	let drawerEl = $state<HTMLElement | null>(null);
	let menuBtn = $state<HTMLButtonElement | null>(null);
	let mainEl = $state<HTMLElement | null>(null);

	// the mobile nav is a modal dialog: focus moves in, Tab stays inside, focus returns to the menu button
	$effect(() => {
		if (drawer) {
			const opener = menuBtn;
			void tick().then(() => (drawerEl ? focusables(drawerEl)[0] : null)?.focus());
			return () => void tick().then(() => (opener ?? null)?.focus());
		}
	});

	function skip(e: MouseEvent) {
		e.preventDefault();
		mainEl?.focus();
	}

	// Cmd/Ctrl+K: new chat from anywhere.
	async function onkey(e: KeyboardEvent) {
		// Cmd/Ctrl+,: open Settings
		if (settingsShortcut(e)) {
			drawer = false;
			return;
		}
		if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
			e.preventDefault();
			drawer = false;
			await goto('/chat');
			window.dispatchEvent(new CustomEvent('synus:new-chat'));
		}
		if (e.key === 'Escape') drawer = false;
		if (drawer) trapTab(e, drawerEl);
	}
</script>

<!-- plain clicks on any /settings/* link open the Settings window instead of navigating -->
<svelte:window onkeydown={onkey} onclickcapture={settingsLinkClick} />

<a
	href="#main"
	onclick={skip}
	class="sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-[70] focus:rounded-md focus:bg-inverse focus:px-3 focus:py-2 focus:text-label focus:text-on-inverse"
	>Skip to main content</a
>
<div class="flex h-dvh flex-col overflow-hidden">
<div inert={drawer}><AnnouncementBanner /></div>
<div class="flex min-h-0 flex-1 overflow-hidden">
	<aside class="hidden w-sidebar shrink-0 border-r border-border md:block" inert={drawer}>
		<Sidebar />
	</aside>

	{#if drawer}
		<div class="fixed inset-0 z-40 md:hidden" role="dialog" aria-modal="true" aria-label="Menu" bind:this={drawerEl}>
			<button
				type="button"
				aria-label="Close menu"
				class="absolute inset-0"
				style="background: var(--overlay)"
				onclick={() => (drawer = false)}
				transition:fade={{ duration: dur(150) }}
			></button>
			<aside
				class="absolute inset-y-0 left-0 w-[min(300px,85vw)] border-r border-border"
				transition:fly={{ x: -300, duration: dur(200), opacity: 1 }}
			>
				<Sidebar onnavigate={() => (drawer = false)} />
			</aside>
		</div>
	{/if}

	<div class="flex min-w-0 flex-1 flex-col" inert={drawer}>
		<header class="flex h-12 shrink-0 items-center justify-between border-b border-border px-2 md:hidden">
			<button
				type="button"
				class="pressable flex h-10 w-10 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="Open menu"
				aria-haspopup="dialog"
				aria-expanded={drawer}
				bind:this={menuBtn}
				onclick={() => (drawer = true)}><Icon name="menu" size={18} /></button
			>
			<a href="/chat" class="flex items-center gap-2" aria-label="Synus">
				<span class="h-2 w-2 rounded-full bg-accent"></span>
				<span class="text-[15px] font-semibold tracking-tight">Synus</span>
			</a>
			<a href="/chat" class="pressable flex h-10 w-10 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="New chat"><Icon name="compose" size={17} /></a>
		</header>
		<main id="main" tabindex="-1" bind:this={mainEl} class="min-h-0 flex-1 overflow-y-auto outline-none">
			{@render children()}
		</main>
	</div>
</div>
</div>

<SettingsOverlay />
