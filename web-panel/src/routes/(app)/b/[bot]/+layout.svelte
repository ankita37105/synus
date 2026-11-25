<script lang="ts">
	// Everything under /b/<bot>: marks the bot as the one on screen (sidebar selection, names).
	import { page } from '$app/state';
	import { bots } from '$lib/state/bots.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	let { children } = $props();
	const botId = $derived(page.params.bot ?? '');
	$effect(() => {
		bots.currentId = botId;
	});
	const bot = $derived(bots.byId(botId));
</script>

{#if !bots.loaded}
	<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
{:else if !bot}
	<div class="flex h-full items-center justify-center px-5" data-testid="bot-not-found">
		<EmptyState icon="bot" title="Bot not found" body="It may have been archived. Pick another bot from the list." />
	</div>
{:else}
	{@render children()}
{/if}
