<script lang="ts">
	// Anchored popover (the only element in the UI that carries a shadow).
	// Keyboard: focus moves to the first item (or the search box, when there is one) on open; Arrow keys /
	// Home / End move between items; Escape and Tab close it and focus goes back to the trigger.
	// The panel never leaves the viewport: it flips up/down to where there is room, caps its height (the
	// body scrolls) and nudges sideways on narrow screens. An optional `header` (e.g. a search box marked
	// data-menu-search) and `footer` stay pinned outside the scrolling body.
	import type { Snippet } from 'svelte';
	import { tick, untrack } from 'svelte';
	import { fly } from 'svelte/transition';
	import { dur } from '$lib/util/a11y';

	interface Props {
		open?: boolean;
		/** where the panel prefers to open relative to the trigger (it flips when there is no room) */
		direction?: 'up' | 'down';
		align?: 'start' | 'end';
		width?: string;
		trigger: Snippet<[{ toggle: () => void; open: boolean; controls: string }]>;
		children: Snippet<[{ close: () => void }]>;
		/** pinned above the scrolling body */
		header?: Snippet<[{ close: () => void }]>;
		/** pinned below the scrolling body */
		footer?: Snippet<[{ close: () => void }]>;
	}
	let {
		open = $bindable(false),
		direction = 'down',
		align = 'start',
		width = 'w-64',
		trigger,
		children,
		header,
		footer
	}: Props = $props();

	const uid = `menu${Math.random().toString(36).slice(2, 9)}`;
	let root = $state<HTMLDivElement | null>(null);
	let panel = $state<HTMLDivElement | null>(null);
	let wasOpen = false;
	// effective placement, measured against the visual viewport each time the menu opens
	let dir = $state<'up' | 'down'>('down');
	let maxH = $state(420);
	let shiftX = $state(0);
	const GAP = 8; // distance to the trigger and to the viewport edge
	const toggle = () => (open = !open);
	const close = () => (open = false);

	const ITEMS = '[role^="menuitem"]:not([disabled]), a[href]';
	const items = () => (panel ? [...panel.querySelectorAll<HTMLElement>(ITEMS)] : []);
	const triggerEl = () => root?.querySelector<HTMLElement>(':scope > button, :scope > a') ?? null;
	const searchEl = () => panel?.querySelector<HTMLElement>('[data-menu-search]') ?? null;

	function viewport() {
		const vv = window.visualViewport;
		return vv
			? { top: vv.offsetTop, left: vv.offsetLeft, w: vv.width, h: vv.height }
			: { top: 0, left: 0, w: window.innerWidth, h: window.innerHeight };
	}
	function place() {
		if (!root) return;
		const vp = viewport();
		const r = root.getBoundingClientRect();
		const above = r.top - vp.top - GAP * 2;
		const below = vp.top + vp.h - r.bottom - GAP * 2;
		const want = Math.min(420, vp.h * 0.6);
		const preferUp = direction === 'up';
		const pref = preferUp ? above : below;
		const other = preferUp ? below : above;
		const flip = pref < Math.min(want, 280) && other > pref;
		dir = preferUp !== flip ? 'up' : 'down';
		maxH = Math.max(120, Math.floor(Math.min(want, flip ? other : pref)));
	}
	function nudge() {
		if (!panel) return;
		const vp = viewport();
		const r = panel.getBoundingClientRect();
		const left = r.left - shiftX;
		const right = r.right - shiftX;
		let dx = 0;
		if (right > vp.left + vp.w - GAP) dx = vp.left + vp.w - GAP - right;
		if (left + dx < vp.left + GAP) dx = vp.left + GAP - left;
		shiftX = Math.round(dx);
		// last resort on very short screens: scroll the page so the whole panel is visible
		panel.scrollIntoView({ block: 'nearest', inline: 'nearest' });
	}
	// scroll the body (never the page) so the picked item sits mid-list
	function centerInBody(el: HTMLElement | undefined) {
		const body = panel?.querySelector<HTMLElement>('[data-menu-body]');
		if (!el || !body) return;
		const b = body.getBoundingClientRect();
		const r = el.getBoundingClientRect();
		body.scrollTop += r.top - b.top - body.clientHeight / 2 + r.height / 2;
	}
	function replace() {
		if (!open) return;
		place();
		void tick().then(nudge);
	}

	// measure before the panel renders so it opens in the right place
	$effect.pre(() => {
		if (open) untrack(place);
	});
	$effect(() => {
		if (!open) return;
		const vv = window.visualViewport;
		vv?.addEventListener('resize', replace);
		return () => vv?.removeEventListener('resize', replace);
	});

	// focus the search box, else the first item (the checked one when there is one) on open;
	// back to the trigger on close
	$effect(() => {
		if (open) {
			wasOpen = true;
			void tick().then(() => {
				nudge();
				const list = items();
				const checked = list.find((el) => el.getAttribute('aria-checked') === 'true');
				const search = searchEl();
				if (search) {
					search.focus({ preventScroll: true });
					centerInBody(checked);
				} else {
					(checked ?? list[0])?.focus();
				}
			});
		} else if (wasOpen) {
			wasOpen = false;
			shiftX = 0;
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
		const inField = !!(e.target as HTMLElement | null)?.matches?.('input, textarea');
		// typing while an item has focus goes to the search box
		if (!inField && e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
			searchEl()?.focus();
			return;
		}
		const list = items();
		if (!list.length) return;
		if (inField && e.key === 'Enter') {
			// Enter in the search box picks the first match
			e.preventDefault();
			list.find((el) => el.getAttribute('role')?.startsWith('menuitem'))?.click();
			return;
		}
		if (inField && (e.key === 'Home' || e.key === 'End')) return; // edit the text instead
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

<svelte:window onpointerdown={onwindow} onresize={replace} />

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="relative inline-block" bind:this={root} onkeydown={onkey}>
	{@render trigger({ toggle, open, controls: uid })}
	{#if open}
		<div
			bind:this={panel}
			id={uid}
			role="menu"
			class="absolute z-popover flex max-w-[calc(100vw-1rem)] flex-col overflow-hidden {width} {align === 'end' ? 'right-0' : 'left-0'} {dir === 'up'
				? 'bottom-full mb-2'
				: 'top-full mt-2'} rounded-card border border-border bg-raised shadow-pop"
			style="max-height:{maxH}px;translate:{shiftX}px 0"
			transition:fly={{ y: dir === 'up' ? 6 : -6, duration: dur(140) }}
		>
			{#if header}<div class="shrink-0 border-b border-border p-1.5">{@render header({ close })}</div>{/if}
			<div class="min-h-0 flex-1 overflow-y-auto overscroll-contain scroll-pt-9 p-1.5" data-menu-body>
				{@render children({ close })}
			</div>
			{#if footer}<div class="shrink-0 border-t border-border p-1.5">{@render footer({ close })}</div>{/if}
		</div>
	{/if}
</div>
