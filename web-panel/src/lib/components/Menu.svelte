<script lang="ts">
	// Anchored popover (the only element in the UI that carries a shadow).
	import type { Snippet } from 'svelte';
	import { fly } from 'svelte/transition';

	interface Props {
		open?: boolean;
		/** where the panel opens relative to the trigger */
		direction?: 'up' | 'down';
		align?: 'start' | 'end';
		width?: string;
		trigger: Snippet<[{ toggle: () => void; open: boolean }]>;
		children: Snippet<[{ close: () => void }]>;
	}
	let {
		open = $bindable(false),
		direction = 'down',
		align = 'start',
		width = 'w-64',
		trigger,
		children
	}: Props = $props();

	let root = $state<HTMLDivElement | null>(null);
	const toggle = () => (open = !open);
	const close = () => (open = false);

	function onwindow(e: Event) {
		if (open && root && !root.contains(e.target as Node)) close();
	}
	function onkey(e: KeyboardEvent) {
		if (open && e.key === 'Escape') close();
	}
</script>

<svelte:window onpointerdown={onwindow} onkeydown={onkey} />

<div class="relative inline-block" bind:this={root}>
	{@render trigger({ toggle, open })}
	{#if open}
		<div
			role="menu"
			class="absolute z-40 {width} {align === 'end' ? 'right-0' : 'left-0'} {direction === 'up'
				? 'bottom-full mb-2'
				: 'top-full mt-2'} rounded-lg border border-border bg-raised p-1.5 shadow-pop"
			transition:fly={{ y: direction === 'up' ? 6 : -6, duration: 140 }}
		>
			{@render children({ close })}
		</div>
	{/if}
</div>
