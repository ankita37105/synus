<script lang="ts">
	// Empty state for a right-panel tab or section: a quiet icon, one line, an optional action.
	// Spec: docs/design/components/RightPanel.md
	import Icon, { ICONS } from '../Icon.svelte';

	interface Props {
		/** an Icon name; unknown names show no icon */
		icon?: string;
		line: string;
		/** a second, quieter line */
		hint?: string;
		action?: { label: string; onclick: () => void };
		class?: string;
	}
	let { icon, line, hint, action, class: cls = '' }: Props = $props();
	const known = (n?: string): n is keyof typeof ICONS => !!n && n in ICONS;
</script>

<div class="flex flex-col items-center gap-2 px-6 py-10 text-center {cls}" data-testid="panel-empty">
	{#if known(icon)}
		<span class="mb-1 grid h-10 w-10 place-items-center rounded-full bg-surface text-subtle" aria-hidden="true">
			<Icon name={icon} size={18} />
		</span>
	{/if}
	<p class="max-w-[16rem] text-sm text-fg-2">{line}</p>
	{#if hint}<p class="max-w-[16rem] text-meta text-subtle">{hint}</p>{/if}
	{#if action}
		<button type="button" class="chip mt-2" data-testid="panel-empty-action" onclick={action.onclick}>{action.label}</button>
	{/if}
</div>
