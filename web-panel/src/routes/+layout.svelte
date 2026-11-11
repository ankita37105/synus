<script lang="ts">
	import '@fontsource-variable/geist';
	import '@fontsource-variable/geist-mono';
	import '../app.css';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { guardRedirect, guardReady } from '$lib/util/guard';
	import Toast from '$lib/components/Toast.svelte';

	let { children } = $props();

	onMount(() => {
		theme.init();
		void app.bootstrap();
	});

	const path = $derived(page.url.pathname);
	const gs = $derived({ status: app.status, onboardingDone: app.onboardingDone, isAdmin: app.isAdmin });

	// Route guard: no session -> /login; session but onboarding incomplete -> /onboarding.
	$effect(() => {
		const to = guardRedirect(gs, path);
		if (to) void goto(to, { replaceState: true });
	});

	const ready = $derived(guardReady(gs, path));
</script>

<svelte:head><title>Synus</title></svelte:head>

{#if ready}
	{@render children()}
{:else}
	<div class="flex h-dvh items-center justify-center" aria-busy="true">
		<span class="h-2.5 w-2.5 rounded-full bg-accent" style="animation: pulse-dot 1.2s ease-in-out infinite"></span>
	</div>
{/if}

<Toast />
