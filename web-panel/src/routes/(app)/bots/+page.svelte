<script lang="ts">
	// /bots: on phones the layout shows the bot list here (the root screen). Wider screens already
	// have the list in the sidebar, so they go straight to the bot on screen.
	import { goto } from '$app/navigation';
	import { bots, botHref } from '$lib/state/bots.svelte';

	$effect(() => {
		if (!bots.loaded || typeof matchMedia !== 'function' || !matchMedia('(min-width: 768px)').matches) return;
		const b = bots.current ?? bots.default;
		if (b) void goto(botHref(b), { replaceState: true });
	});
</script>

<svelte:head><title>Bots · Synus</title></svelte:head>
