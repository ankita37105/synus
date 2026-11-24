<script lang="ts">
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Logo from '$lib/components/Logo.svelte';
	import SiteFooter from '$lib/components/SiteFooter.svelte';
	import Hero from '$lib/components/landing/Hero.svelte';
	import ProductPreview from '$lib/components/landing/ProductPreview.svelte';
	import HowItWorks from '$lib/components/landing/HowItWorks.svelte';
	import Features from '$lib/components/landing/Features.svelte';
	import Security from '$lib/components/landing/Security.svelte';
	import UseCases from '$lib/components/landing/UseCases.svelte';
	import FAQ from '$lib/components/landing/FAQ.svelte';
	import FinalCTA from '$lib/components/landing/FinalCTA.svelte';

	const nav = [
		{ href: '#features', label: 'Features' },
		{ href: '#how', label: 'How it works' },
		{ href: '#security', label: 'Security' },
		{ href: '#faq', label: 'FAQ' }
	] as const;

	let menuOpen = $state(false);
	let scrolled = $state(false);

	function onScroll() {
		scrolled = window.scrollY > 8;
	}

	function onKey(e: KeyboardEvent) {
		if (e.key === 'Escape' && menuOpen) menuOpen = false;
	}

	$effect(() => {
		onScroll();
	});
</script>

<svelte:head>
	<title>Synus — your own AI agent, on your own server</title>
	<meta
		name="description"
		content="Synus is a free AI agent you chat with. Start in the browser with your own model key, or run it on your own VPS around the clock: it runs commands, deploys apps, browses with saved logins, researches and codes, with approvals before risky actions."
	/>
</svelte:head>

<svelte:window onscroll={onScroll} onkeydown={onKey} />

<div class="landing flex min-h-dvh flex-col">
	<a
		href="#main"
		class="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-3 focus:z-modal focus:rounded-md focus:bg-raised focus:px-3 focus:py-2 focus:text-sm"
		>Skip to content</a
	>

	<header
		class="site-header sticky top-0 z-panel w-full border-b transition-colors duration-200"
		class:scrolled={scrolled || menuOpen}
	>
		<div class="mx-auto flex h-16 w-full max-w-6xl items-center justify-between gap-4 px-6">
			<Logo href="/" size={22} />

			<nav class="hidden items-center gap-1 md:flex" aria-label="Primary">
				{#each nav as item (item.href)}
					<a
						href={item.href}
						class="rounded-full px-3 py-1.5 text-sm text-muted transition-colors hover:bg-hover hover:text-fg"
						>{item.label}</a
					>
				{/each}
			</nav>

			<div class="flex items-center gap-1">
				<button
					type="button"
					class="pressable flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
					aria-label={theme.value === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
					onclick={() => theme.toggle()}
					><Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={16} /></button
				>
				<div class="hidden items-center gap-1 sm:flex">
					{#if app.status === 'authed'}
						<Button href="/chat" variant="primary" size="sm">Open Synus</Button>
					{:else}
						<Button href="/login" variant="ghost" size="sm">Log in</Button>
						<Button href="/signup" variant="primary" size="sm">Sign up</Button>
					{/if}
				</div>
				<button
					type="button"
					class="pressable flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg md:hidden"
					aria-label={menuOpen ? 'Close menu' : 'Open menu'}
					aria-expanded={menuOpen}
					aria-controls="mobile-nav"
					onclick={() => (menuOpen = !menuOpen)}
					><Icon name={menuOpen ? 'x' : 'menu'} size={18} /></button
				>
			</div>
		</div>

		{#if menuOpen}
			<nav id="mobile-nav" class="mobile-nav border-t border-border md:hidden" aria-label="Mobile">
				<ul class="mx-auto flex max-w-6xl flex-col px-4 py-3">
					{#each nav as item (item.href)}
						<li>
							<a
								href={item.href}
								class="block rounded-md px-3 py-2.5 text-base text-muted hover:bg-hover hover:text-fg"
								onclick={() => (menuOpen = false)}>{item.label}</a
							>
						</li>
					{/each}
				</ul>
				<div class="mx-auto flex max-w-6xl gap-2 border-t border-border px-6 py-4 sm:hidden">
					{#if app.status === 'authed'}
						<Button href="/chat" variant="primary" size="md" class="flex-1">Open Synus</Button>
					{:else}
						<Button href="/login" variant="ghost" size="md" class="flex-1">Log in</Button>
						<Button href="/signup" variant="primary" size="md" class="flex-1">Sign up</Button>
					{/if}
				</div>
			</nav>
		{/if}
	</header>

	<main id="main" tabindex="-1" class="flex-1 outline-none">
		<Hero />
		<ProductPreview />
		<HowItWorks />
		<Features />
		<Security />
		<UseCases />
		<FAQ />
		<FinalCTA />
	</main>

	<SiteFooter />
</div>

<style>
	.site-header {
		border-color: transparent;
		background: transparent;
	}
	.site-header.scrolled {
		border-color: var(--border);
		background: color-mix(in srgb, var(--bg) 82%, transparent);
		backdrop-filter: saturate(140%) blur(12px);
		-webkit-backdrop-filter: saturate(140%) blur(12px);
	}
	.mobile-nav {
		background: var(--bg);
	}
	.landing :global(section[id]) {
		scroll-margin-top: 5rem;
	}
	@media (prefers-reduced-motion: reduce) {
		.site-header {
			transition: none;
		}
	}
</style>
