<script lang="ts">
	// Design system v2 kit: every new bot-first component in all its states.
	// Each builder adds one file in ./sections/ (NN-Name.svelte); they are picked up here.
	import type { Component } from 'svelte';
	import { theme } from '$lib/state/theme.svelte';

	const mods = import.meta.glob<{ default: Component }>('./sections/*.svelte', { eager: true });
	const sections = Object.entries(mods)
		.sort(([a], [b]) => a.localeCompare(b))
		.map(([path, mod]) => ({
			id: path.replace(/^.*\/(\d+-)?/, '').replace(/\.svelte$/, ''),
			C: mod.default
		}));
</script>

<svelte:head>
	<title>Design kit · Synus</title>
	<meta name="robots" content="noindex" />
</svelte:head>

<div class="min-h-dvh bg-bg text-fg">
	<header
		class="sticky top-0 z-sticky flex items-center gap-3 border-b border-border bg-bg/90 px-6 py-3 backdrop-blur"
	>
		<h1 class="text-label">Synus design kit v2</h1>
		<nav class="flex flex-1 gap-2 overflow-x-auto text-meta text-muted" aria-label="Sections">
			{#each sections as s (s.id)}
				<a class="chip shrink-0" href="#{s.id}">{s.id}</a>
			{/each}
		</nav>
		<button class="chip" type="button" onclick={() => theme.toggle()} data-testid="kit-theme">
			Theme
		</button>
	</header>
	<main class="mx-auto flex max-w-[1200px] flex-col gap-12 px-6 py-8">
		{#each sections as s (s.id)}
			<section id={s.id} class="isolate scroll-mt-20" data-testid="kit-section">
				<h2 class="mb-4 text-title">{s.id}</h2>
				<s.C />
			</section>
		{/each}
	</main>
</div>
