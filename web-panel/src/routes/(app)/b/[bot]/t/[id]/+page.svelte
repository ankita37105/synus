<script lang="ts">
	// An extra thread of a bot.
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { bots } from '$lib/state/bots.svelte';
	import ChatView from '$lib/components/chat/ChatView.svelte';

	const id = $derived(page.params.id ?? '');
	const thread = $derived(app.threads.find((t) => t.id === id));
	// the chat's own bot wins (an old link with the wrong bot still shows the right name)
	const bot = $derived((thread ? bots.botOf(thread) : null) ?? bots.byId(page.params.bot ?? '') ?? null);
</script>

<svelte:head><title>{thread?.title ?? 'Chat'} · Synus</title></svelte:head>

{#key id}<ChatView threadId={id} {bot} />{/key}
