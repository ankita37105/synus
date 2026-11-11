<script lang="ts">
	import type { Snippet } from 'svelte';
	import Icon, { type IconName } from './Icon.svelte';
	interface Props {
		icon?: IconName;
		title: string;
		body?: string;
		children?: Snippet;
	}
	let { icon, title, body, children }: Props = $props();
</script>

<div class="flex flex-col items-center px-6 py-16 text-center">
	{#if icon}
		<span class="mb-4 flex h-11 w-11 items-center justify-center rounded-full border border-border text-muted">
			<Icon name={icon} size={20} />
		</span>
	{/if}
	<h2 class="text-base font-medium">{title}</h2>
	{#if body}<p class="mt-1.5 max-w-sm text-sm text-muted">{body}</p>{/if}
	{#if children}<div class="mt-5">{@render children()}</div>{/if}
</div>
