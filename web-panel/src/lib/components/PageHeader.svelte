<script lang="ts">
	import type { Snippet } from 'svelte';
	interface Props {
		title: string;
		subtitle?: string;
		actions?: Snippet;
	}
	let { title, subtitle, actions }: Props = $props();
</script>

<header class="mb-8 flex flex-wrap items-end justify-between gap-4">
	<div class="min-w-0">
		<h1 class="page-title">{title}</h1>
		{#if subtitle}<p class="mt-1 max-w-xl text-sm text-muted">{subtitle}</p>{/if}
	</div>
	{#if actions}<div class="flex items-center gap-2">{@render actions()}</div>{/if}
</header>
