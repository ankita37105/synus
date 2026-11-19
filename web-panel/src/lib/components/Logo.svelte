<script lang="ts">
	// Synus brand: an accent dot (the agent) held by two sync arcs (your
	// server and Synus, kept in step). Arcs use currentColor so the mark
	// follows the surrounding text colour in light and dark themes.
	let {
		size = 20,
		markOnly = false,
		href,
		class: klass = ''
	}: { size?: number; markOnly?: boolean; href?: string; class?: string } = $props();

	const wordSize = $derived(Math.round(size * 0.85));
</script>

{#snippet content()}
	<svg
		width={size}
		height={size}
		viewBox="0 0 24 24"
		fill="none"
		aria-hidden="true"
		class="shrink-0"
	>
		<path d="M5.07 8A8 8 0 0 1 18.13 6.86" stroke="currentColor" stroke-width="2" stroke-linecap="round" opacity="0.9" />
		<path d="M18.93 16A8 8 0 0 1 5.87 17.14" stroke="currentColor" stroke-width="2" stroke-linecap="round" opacity="0.9" />
		<circle cx="12" cy="12" r="3.6" fill="var(--accent)" />
	</svg>
	{#if !markOnly}
		<span class="font-semibold tracking-tight" style="font-size: {wordSize}px; line-height: 1">Synus</span>
	{/if}
{/snippet}

{#if href}
	<a {href} class="inline-flex items-center gap-2 {klass}" aria-label="Synus home">
		{@render content()}
	</a>
{:else}
	<span class="inline-flex items-center gap-2 {klass}" role="img" aria-label="Synus">
		{@render content()}
	</span>
{/if}
