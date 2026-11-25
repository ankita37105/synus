<script lang="ts">
	// "New bot": the interview as its own page. The Phase 1 shell mounts NewBotInterview in the default bot's DM instead.
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import NewBotInterview from '$lib/components/templates/NewBotInterview.svelte';
</script>

<svelte:head><title>New bot · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-xl px-5 py-10 sm:px-8">
	<PageHeader title="New bot" subtitle="Answer four short questions. You see the result before anything is created." />
	<NewBotInterview />
	<div class="mt-8"><Button href="/templates" variant="ghost" size="sm">Browse templates instead</Button></div>
</div>
