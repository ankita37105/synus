<script lang="ts">
	// One block in a Settings pane: a title, a one-line description, then the content.
	// Blocks are split by a hairline (see .settings-body in SettingsOverlay), never boxed.
	import type { Snippet } from 'svelte';

	interface Props {
		title: string;
		description?: string;
		/** id for the heading (aria-labelledby); one is made up if missing */
		id?: string;
		testid?: string;
		tone?: 'default' | 'danger';
		/** small controls on the right of the title (e.g. an Add button) */
		actions?: Snippet;
		children?: Snippet;
	}
	let { title, description, id, testid, tone = 'default', actions, children }: Props = $props();
	const hid = $derived(id ?? `set-${title.toLowerCase().replace(/[^a-z0-9]+/g, '-')}`);
</script>

<section aria-labelledby={hid} data-testid={testid}>
	<header class="mb-4 flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
		<div class="min-w-0 flex-1">
			<h3 id={hid} class="text-label {tone === 'danger' ? 'text-danger' : 'text-fg'}">{title}</h3>
			{#if description}<p class="mt-0.5 max-w-xl text-sm text-muted">{description}</p>{/if}
		</div>
		{#if actions}<div class="flex shrink-0 items-center gap-2">{@render actions()}</div>{/if}
	</header>
	{@render children?.()}
</section>
