<script lang="ts">
	// A fresh extra thread with the bot: the first message creates it (/b/<bot>/t/<id>).
	import { page } from '$app/state';
	import { bots } from '$lib/state/bots.svelte';
	import NewChat from '$lib/components/chat/NewChat.svelte';

	const bot = $derived(bots.byId(page.params.bot ?? '') ?? null);
	const projectId = $derived(page.url.searchParams.get('project'));
</script>

<svelte:head><title>New thread · Synus</title></svelte:head>

{#key bot?.id}<NewChat {bot} {projectId} />{/key}
