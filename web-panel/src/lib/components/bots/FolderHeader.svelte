<script lang="ts">
	// Collapsible sidebar section header: chevron, sentence-case name, count, and an optional "+"
	// that shows on hover / focus (always on touch screens). Enter/Space toggle (native button);
	// ArrowRight opens, ArrowLeft closes.
	import type { Snippet } from 'svelte';
	import Icon from '../Icon.svelte';
	import Menu from '../Menu.svelte';

	interface Props {
		name: string;
		count?: number;
		collapsed: boolean;
		ontoggle: () => void;
		/** shows the "+" action (e.g. new bot in this folder) */
		onadd?: () => void;
		/** accessible name for the "+" button */
		addLabel?: string;
		/** id of the list this header controls */
		controls?: string;
		/** items of a "..." menu next to the header (e.g. Rename, Delete) */
		menu?: Snippet<[{ close: () => void }]>;
		/** accessible name for the "..." button */
		menuLabel?: string;
		class?: string;
	}
	let {
		name,
		count,
		collapsed,
		ontoggle,
		onadd,
		addLabel,
		controls,
		menu,
		menuLabel,
		class: cls = ''
	}: Props = $props();

	function onkeydown(e: KeyboardEvent) {
		if ((e.key === 'ArrowRight' && collapsed) || (e.key === 'ArrowLeft' && !collapsed)) {
			e.preventDefault();
			ontoggle();
		}
	}
</script>

<div class="group flex items-center gap-1 pr-1 {cls}" data-testid="folder-header" data-collapsed={collapsed}>
	<button
		type="button"
		class="pressable flex min-h-8 min-w-0 flex-1 items-center gap-1.5 rounded-ctl px-2 text-left text-meta text-muted hover:text-fg [@media(pointer:coarse)]:min-h-11"
		aria-expanded={!collapsed}
		aria-controls={controls}
		onclick={ontoggle}
		{onkeydown}
		data-testid="folder-toggle"
	>
		<Icon
			name="chevron-down"
			size={14}
			class="shrink-0 text-subtle transition-transform duration-fast motion-reduce:transition-none {collapsed
				? '-rotate-90'
				: ''}"
		/>
		<span class="truncate font-medium">{name}</span>
		{#if count != null}
			<span class="shrink-0 tabular-nums text-subtle"
				><span class="sr-only">, </span>{count}<span class="sr-only"> {count === 1 ? 'item' : 'items'}</span></span
			>
		{/if}
	</button>
	{#if menu}
		<Menu align="end" width="w-48">
			{#snippet trigger({ toggle, open, controls: mc })}
				<button
					type="button"
					class="pressable grid h-7 w-7 shrink-0 place-items-center rounded-full text-subtle hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 {open ? 'opacity-100' : 'opacity-0'}"
					aria-label={menuLabel ?? `Options for ${name}`}
					title={menuLabel ?? `Options for ${name}`}
					aria-haspopup="menu"
					aria-expanded={open}
					aria-controls={open ? mc : undefined}
					onclick={toggle}
					data-testid="folder-menu"><Icon name="more" size={14} /></button
				>
			{/snippet}
			{#snippet children({ close })}{@render menu({ close })}{/snippet}
		</Menu>
	{/if}
	{#if onadd}
		<button
			type="button"
			class="pressable grid h-7 w-7 shrink-0 place-items-center rounded-full text-subtle opacity-0 hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
			aria-label={addLabel ?? `Add to ${name}`}
			title={addLabel ?? `Add to ${name}`}
			onclick={onadd}
			data-testid="folder-add"><Icon name="plus" size={14} /></button
		>
	{/if}
</div>
