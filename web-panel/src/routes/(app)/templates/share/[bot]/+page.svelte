<script lang="ts">
	// Standalone "Share as template" page for one bot: /templates/share/{bot id}. The default bot's id is "agent".
	// The Phase 1 shell mounts ShareTemplateFlow from BotSettings' onshare instead; this page is the fallback.
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import ShareTemplateFlow from '$lib/components/templates/ShareTemplateFlow.svelte';

	const botId = $derived(page.params.bot ?? 'agent');
	const name = $derived(botId === 'agent' ? app.agentName : (page.url.searchParams.get('name') ?? 'this bot'));
</script>

<svelte:head><title>Share as template · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-xl px-5 py-10 sm:px-8">
	<PageHeader title="Share as template" subtitle="Turn {name} into a template anyone with the link can add. Secrets and personal details never go in." />
	<ShareTemplateFlow {botId} botName={name} look={{ shape: 'orb', color: 1 }} open mode="inline" />
	<div class="mt-6"><Button href="/templates" variant="ghost" size="sm">Back to templates</Button></div>
</div>
