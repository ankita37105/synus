<script lang="ts">
	// Public layout for legal / trust pages. No auth required: the route guard
	// must list these paths as public (see $lib/util/guard.ts).
	import Logo from '$lib/components/Logo.svelte';
	import SiteFooter from '$lib/components/SiteFooter.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';

	let { children } = $props();
</script>

<a
	href="#main"
	class="sr-only z-modal rounded-md bg-inverse px-4 py-2 text-sm font-medium text-on-inverse focus:not-sr-only focus:fixed focus:left-4 focus:top-4"
	>Skip to content</a
>

<div class="flex min-h-dvh flex-col">
	<header class="sticky top-0 z-panel border-b border-border backdrop-blur" style="background: color-mix(in srgb, var(--bg) 88%, transparent)">
		<div class="mx-auto flex h-16 w-full max-w-5xl items-center justify-between gap-4 px-6">
			<Logo href="/" size={22} />
			<nav aria-label="Account" class="flex items-center gap-1">
				<button
					type="button"
					class="pressable mr-1 flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
					aria-label={theme.value === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
					onclick={() => theme.toggle()}><Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={16} /></button
				>
				{#if app.status === 'authed'}
					<Button href="/chat" variant="primary" size="sm">Open Synus</Button>
				{:else}
					<Button href="/login" variant="ghost" size="sm">Log in</Button>
					<Button href="/signup" variant="primary" size="sm">Sign up</Button>
				{/if}
			</nav>
		</div>
	</header>

	<main id="main" tabindex="-1" class="flex-1 outline-none">
		{@render children()}
	</main>

	<SiteFooter />
</div>
