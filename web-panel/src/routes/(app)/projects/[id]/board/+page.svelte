<script lang="ts">
	// A project's board: four columns of work, with the Blocked reason on the card.
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { board } from '$lib/state/board.svelte';
	import Board from '$lib/components/board/Board.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Button from '$lib/components/Button.svelte';

	const id = $derived(page.params.id ?? '');
	const project = $derived(app.projects.find((p) => p.id === id));
	const name = $derived(project?.name ?? board.of(id).meta?.name ?? 'Project');
</script>

<svelte:head><title>{name} board · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-7xl px-5 py-10 sm:px-8">
	<PageHeader title="{name} board" subtitle="What is planned, in progress, blocked and done. Drag a card, or use its Move menu." />
	<p class="-mt-4 mb-6"><a href="/projects" class="text-sm text-accent hover:underline" data-testid="board-back">All projects</a></p>
	{#if app.dataLoaded && !project && !board.of(id).loaded}
		<EmptyState icon="folder" title="Project not found" body="It may have been deleted.">
			<Button href="/projects" variant="secondary" size="sm">Back to projects</Button>
		</EmptyState>
	{:else}
		<Board boardId={id} />
	{/if}
</div>
