<script lang="ts">
	import type { Thread } from '$lib/api/types';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';

	interface Props {
		thread: Thread;
		active?: boolean;
		state?: 'running' | 'waiting' | null;
		ondelete?: () => void;
		onnavigate?: () => void;
	}
	let { thread, active = false, state = null, ondelete, onnavigate }: Props = $props();
</script>

<div
	class="group relative flex items-center rounded-md {active ? 'bg-hover' : 'hover:bg-surface'} pressable"
>
	<a
		href="/chat/{thread.id}"
		class="flex min-w-0 flex-1 items-center gap-2 py-1.5 pl-3 pr-8 text-label {active ? 'text-fg' : 'text-muted group-hover:text-fg'}"
		aria-current={active ? 'page' : undefined}
		onclick={onnavigate}
	>
		{#if state}<Dot state={state} /><span class="sr-only">{state === 'waiting' ? 'Waiting for you:' : 'Running:'}</span>{/if}
		<span class="truncate font-normal">{thread.title || 'New chat'}</span>
	</a>
	{#if ondelete}
		<button
			type="button"
			class="pressable absolute right-1 flex h-7 w-7 items-center justify-center rounded-full text-subtle opacity-0 hover:bg-raised hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100"
			aria-label="Delete chat: {thread.title || 'New chat'}"
			onclick={ondelete}><Icon name="trash" size={14} /></button
		>
	{/if}
</div>
