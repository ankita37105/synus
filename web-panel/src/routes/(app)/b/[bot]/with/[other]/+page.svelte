<script lang="ts">
	// Read-only pair view: everything bot A and bot B said to each other (/b/<A>/with/<B>).
	import { page } from '$app/state';
	import { goto, afterNavigate } from '$app/navigation';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import BotPairView from '$lib/components/cards/BotPairView.svelte';

	const botId = $derived(page.params.bot ?? '');
	const otherId = $derived(page.params.other ?? '');
	const name = $derived(bots.byId(botId)?.name ?? 'Bot');
	// history.back() is only safe when the page before this one is inside the app; a deep link or a
	// pasted URL would otherwise leave the site. SvelteKit tells us where we came from.
	let cameFromApp = $state(false);
	afterNavigate((nav) => {
		cameFromApp = nav.from != null && nav.type !== 'enter';
	});
	const close = () => {
		if (cameFromApp && typeof history !== 'undefined' && history.length > 1) history.back();
		else void goto(botHref(botId));
	};
</script>

<svelte:head><title>{name} and another bot · Synus</title></svelte:head>

<BotPairView {botId} {otherId} onclose={close} />
