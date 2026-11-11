<script lang="ts">
	// Anchored popover (the only element in the UI that carries a shadow).
	// Keyboard: focus moves to the first item on open; Arrow keys / Home / End move between items;
	// Escape and Tab close it and focus goes back to the trigger.
	import type { Snippet } from 'svelte';
	import { tick } from 'svelte';
	import { fly } from 'svelte/transition';
	import { dur } from '$lib/util/a11y';

	interface Props {
		open?: boolean;
		/** where the panel opens relative to the trigger */
		direction?: 'up' | 'down';
		align?: 'start' | 'end';
		width?: string;
		trigger: Snippet<[{ toggle: () => void; open: boolean; controls: string }]>;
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

	const uid = `menu${Math.random().toString(36).slice(2, 9)}`;
	let root = $state<HTMLDivElement | null>(null);
	let panel = $state<HTMLDivElement | null>(null);
	let wasOpen = false;
	const toggle = () => (open = !open);
	const close = () => (open = false);

	const ITEMS = '[role^="menuitem"]:not([disabled]), a[href]';
	const items = () => (panel ? [...panel.querySelectorAll<HTMLElement>(ITEMS)] : []);
	const triggerEl = () => root?.querySelector<HTMLElement>(':scope > button, :scope > a') ?? null;

	// focus the first item (the checked one when there is one) on open; back to the trigger on close
	$effect(() => {
		if (open) {
			wasOpen = true;
			void tick().then(() => {
				const list = items();
				(list.find((el) => el.getAttribute('aria-checked') === 'true') ?? list[0])?.focus();
			});
		} else if (wasOpen) {
			wasOpen = false;
			// only pull focus back when it was inside the menu (not when the user clicked elsewhere)
			if (!root || root.contains(document.activeElement) || document.activeElement === document.body)
				triggerEl()?.focus();
		}
	});

	function onwindow(e: Event) {
		if (open && root && !root.contains(e.target as Node)) {
			wasOpen = false; // focus follows the user's click
			close();
		}
	}
	function onkey(e: KeyboardEvent) {
		if (!open) return;
		if (e.key === 'Escape') {
			e.stopPropagation(); // do not also close a modal this menu sits in
			close();
			return;
		}
		if (e.key === 'Tab') {
			// leave the menu: closing puts focus on the trigger, Tab then moves on from there
			close();
			triggerEl()?.focus();
			return;
		}
		const list = items();
		if (!list.length) return;
		const i = list.indexOf(document.activeElement as HTMLElement);
		let next = -1;
		if (e.key === 'ArrowDown') next = i < 0 ? 0 : (i + 1) % list.length;
		else if (e.key === 'ArrowUp') next = i < 0 ? list.length - 1 : (i - 1 + list.length) % list.length;
		else if (e.key === 'Home') next = 0;
		else if (e.key === 'End') next = list.length - 1;
		if (next >= 0) {
			e.preventDefault();
			list[next]?.focus();
		}
	}
</script>

<svelte:window onpointerdown={onwindow} />

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="relative inline-block" bind:this={root} onkeydown={onkey}>
	{@render trigger({ toggle, open, controls: uid })}
	{#if open}
		<div
			bind:this={panel}
			id={uid}
			role="menu"
			class="absolute z-40 {width} {align === 'end' ? 'right-0' : 'left-0'} {direction === 'up'
				? 'bottom-full mb-2'
				: 'top-full mt-2'} rounded-lg border border-border bg-raised p-1.5 shadow-pop"
			transition:fly={{ y: direction === 'up' ? 6 : -6, duration: dur(140) }}
		>
			{@render children({ close })}
		</div>
	{/if}
</div>
