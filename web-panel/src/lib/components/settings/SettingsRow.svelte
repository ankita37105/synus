<script lang="ts">
	// A settings row: label (and an optional hint) on the left, the control on the right.
	// Stack rows in a `divide-y divide-border border-y border-border` wrapper for hairlines between them.
	import type { Snippet } from 'svelte';

	interface Props {
		label: string;
		hint?: string;
		/** extra line under the hint, e.g. an error */
		below?: Snippet;
		children?: Snippet;
	}
	let { label, hint, below, children }: Props = $props();
</script>

<div class="flex items-center justify-between gap-6 py-3.5">
	<div class="min-w-0">
		<p class="text-base text-fg">{label}</p>
		{#if hint}<p class="mt-0.5 text-sm text-muted">{hint}</p>{/if}
		{@render below?.()}
	</div>
	<div class="flex shrink-0 items-center gap-2">{@render children?.()}</div>
</div>
