<script lang="ts">
	// A bot's full board: four columns of its work, with the Blocked reason on the card.
	import { page } from '$app/state';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import Board from '$lib/components/board/Board.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';

	const bot = $derived(bots.byId(page.params.bot ?? ''));
	const name = $derived(bot?.name ?? 'Bot');
</script>

<svelte:head><title>{name} board · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-7xl overflow-y-auto px-5 py-10 sm:px-8">
	<PageHeader title="{name} board" subtitle="What is planned, in progress, blocked and done. Drag a card, or use its Move menu." />
	{#if bot}
		<p class="-mt-4 mb-6"><a href={botHref(bot)} class="text-sm text-accent hover:underline" data-testid="board-back">Back to {name}</a></p>
		<Board boardId={bot.id} />
	{/if}
</div>
