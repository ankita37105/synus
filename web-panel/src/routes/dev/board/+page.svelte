<script lang="ts">
	// Live (hub-backed) view of the Phase 6 pieces that have no screen yet: the bot work log, the
	// compact board and the brief. The Phase 1 shell mounts WorkLogTab and BoardTab in the right
	// panel; until then this page is where they run against the hub or the mock.
	// /dev/board?bot=<bot id>&board=<project or bot id>
	import { page } from '$app/state';
	import BoardTab from '$lib/components/board/BoardTab.svelte';
	import WorkLogTab from '$lib/components/board/WorkLogTab.svelte';
	import BriefCard from '$lib/components/board/BriefCard.svelte';
	import BriefSettings from '$lib/components/board/BriefSettings.svelte';

	const bot = $derived(page.url.searchParams.get('bot') ?? 'bot_main');
	const boardId = $derived(page.url.searchParams.get('board') ?? bot);
</script>

<svelte:head>
	<title>Board and work log · Synus</title>
	<meta name="robots" content="noindex" />
</svelte:head>

<main class="mx-auto flex max-w-4xl flex-col gap-8 px-6 py-8">
	<h1 class="text-title">Board and work log</h1>
	<BriefCard />
	<BriefSettings />
	<div class="grid gap-8 md:grid-cols-2">
		<section aria-label="Work log"><h2 class="mb-2 text-label text-muted">Work log</h2><WorkLogTab botId={bot} /></section>
		<section aria-label="Board"><h2 class="mb-2 text-label text-muted">Board</h2><BoardTab {boardId} /></section>
	</div>
</main>
