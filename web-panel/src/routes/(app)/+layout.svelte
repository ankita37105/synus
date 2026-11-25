<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { fade, fly } from 'svelte/transition';
	import { dur, focusables, trapTab } from '$lib/util/a11y';
	import BotSidebar from '$lib/components/shell/BotSidebar.svelte';
	import AnnouncementBanner from '$lib/components/AnnouncementBanner.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Logo from '$lib/components/Logo.svelte';
	import SettingsOverlay from '$lib/components/settings/SettingsOverlay.svelte';
	import { settingsLinkClick, settingsShortcut } from '$lib/state/settings.svelte';

	let { children } = $props();
	let drawer = $state(false);
	let drawerEl = $state<HTMLElement | null>(null);
	let menuBtn = $state<HTMLButtonElement | null>(null);
	let mainEl = $state<HTMLElement | null>(null);
	// phones: /bots is the root list; a bot's chat is a pushed full screen with its own back button
	const path = $derived(page.url.pathname);
	const inBot = $derived(path.startsWith('/b/'));
	const isList = $derived(path === '/bots');
	$effect(() => {
		// outside a bot page no bot is selected in the list
		if (!inBot) bots.currentId = null;
	});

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

	// Cmd/Ctrl+K: a new thread with the bot on screen (the default bot elsewhere).
	async function onkey(e: KeyboardEvent) {
		// Cmd/Ctrl+,: open Settings
		if (settingsShortcut(e)) {
			drawer = false;
			return;
		}
		if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
			e.preventDefault();
			drawer = false;
			const b = bots.current ?? bots.default;
			await goto(b ? `${botHref(b)}/new` : '/chat/new');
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
	class="sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-toast focus:rounded-md focus:bg-inverse focus:px-3 focus:py-2 focus:text-label focus:text-on-inverse"
	>Skip to main content</a
>
<div class="flex h-dvh flex-col overflow-hidden">
<div inert={drawer}><AnnouncementBanner /></div>
<div class="flex min-h-0 flex-1 overflow-hidden">
	<aside class="hidden w-sidebar2 shrink-0 border-r border-border md:block" inert={drawer}>
		<BotSidebar />
	</aside>

	{#if drawer}
		<div class="fixed inset-0 z-modal md:hidden" role="dialog" aria-modal="true" aria-label="Menu" bind:this={drawerEl}>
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
				<BotSidebar onnavigate={() => (drawer = false)} />
			</aside>
		</div>
	{/if}

	<div class="flex min-w-0 flex-1 flex-col" inert={drawer}>
		<header class="flex h-12 shrink-0 items-center justify-between border-b border-border px-2 md:hidden {inBot || isList ? '!hidden' : ''}">
			<button
				type="button"
				class="pressable flex h-11 w-11 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="Open menu"
				aria-haspopup="dialog"
				aria-expanded={drawer}
				bind:this={menuBtn}
				onclick={() => (drawer = true)}><Icon name="menu" size={18} /></button
			>
			<a href="/chat" class="flex min-h-11 items-center px-2" aria-label="Synus"><Logo size={18} /></a>
			<a href="/chat/new" class="pressable flex h-11 w-11 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="New chat"><Icon name="compose" size={17} /></a>
		</header>
		<main id="main" tabindex="-1" bind:this={mainEl} class="min-h-0 flex-1 outline-none {inBot ? 'overflow-hidden' : 'overflow-y-auto'}">
			{#if isList}
				<!-- phones: the bot list is the root screen (desktop shows the list in the sidebar) -->
				<div class="h-full md:hidden" data-testid="bots-root"><BotSidebar /></div>
				<div class="hidden h-full md:block">{@render children()}</div>
			{:else}
				{@render children()}
			{/if}
		</main>
	</div>
</div>
</div>

<SettingsOverlay />
