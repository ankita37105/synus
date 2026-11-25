<script lang="ts">
	// A titled group inside the right panel: "Routines  +", then its rows.
	// Spec: docs/design/components/RightPanel.md
	import type { Snippet } from 'svelte';
	import Icon from '../Icon.svelte';

	interface Props {
		title: string;
		/** small text after the title, e.g. a count */
		meta?: string;
		/** shows a "+" button; addLabel names it for screen readers ("Add routine") */
		onadd?: () => void;
		addLabel?: string;
		/** extra controls at the right of the title row */
		actions?: Snippet;
		children?: Snippet;
		class?: string;
	}
	let { title, meta, onadd, addLabel, actions, children, class: cls = '' }: Props = $props();
	const uid = `ps${Math.random().toString(36).slice(2, 9)}`;
</script>

<section class="flex flex-col gap-1 px-2 py-3 {cls}" aria-labelledby="{uid}-h" data-testid="panel-section">
	<div class="flex h-8 coarse:h-11 items-center gap-2 pl-2 pr-0.5">
		<h3 id="{uid}-h" class="min-w-0 flex-1 truncate text-sm font-medium text-fg-2">
			{title}{#if meta}<span class="meta ml-2 font-normal">{meta}</span>{/if}
		</h3>
		{@render actions?.()}
		{#if onadd}
			<button
				type="button"
				class="pressable grid h-7 w-7 coarse:h-11 coarse:w-11 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label={addLabel ?? `Add to ${title}`}
				title={addLabel ?? 'Add'}
				data-testid="panel-section-add"
				onclick={onadd}
			>
				<Icon name="plus" size={15} />
			</button>
		{/if}
	</div>
	{@render children?.()}
</section>
