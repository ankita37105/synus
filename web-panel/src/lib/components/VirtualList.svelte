<script lang="ts" generics="T">
	// A fixed-row-height virtual list: only the rows in view (plus `overscan` above and below) are in
	// the DOM, so hundreds or thousands of rows stay cheap. It is its own scroll box and fills the
	// height its parent gives it (or `height` px). children(item, index) renders one row; index is the
	// row's position in `items`.
	import type { Snippet } from 'svelte';
	import { onMount } from 'svelte';

	interface Props {
		items: T[];
		itemHeight: number;
		overscan?: number;
		children: Snippet<[T, number]>;
		/** fixed viewport height in px; omit to fill the parent */
		height?: number;
		/** stable key per row (default: its index) */
		key?: (item: T, index: number) => string | number;
		class?: string;
		label?: string;
		/** let wheel scrolling continue into the parent at the ends (for lists nested in a scrolling page) */
		chain?: boolean;
	}
	let { items, itemHeight, overscan = 6, children, height, key, class: cls = '', label, chain = false }: Props = $props();

	let el = $state<HTMLDivElement>();
	let scrollTop = $state(0);
	let measured = $state(0);

	onMount(() => {
		if (!el) return;
		measured = el.clientHeight;
		if (typeof ResizeObserver === 'undefined') return;
		const ro = new ResizeObserver(() => el && (measured = el.clientHeight));
		ro.observe(el);
		return () => ro.disconnect();
	});

	// jsdom and a parent without a height report 0: fall back to the window so something renders
	const viewport = $derived(height ?? (measured || (typeof window !== 'undefined' ? window.innerHeight : 600)));
	const rowH = $derived(Math.max(1, itemHeight));
	const total = $derived(items.length * rowH);
	const start = $derived(Math.max(0, Math.floor(scrollTop / rowH) - overscan));
	const end = $derived(Math.min(items.length, Math.ceil((scrollTop + viewport) / rowH) + overscan));
	const rows = $derived(
		items.slice(start, Math.max(start, end)).map((item, i) => ({ item, index: start + i }))
	);
</script>

<div
	bind:this={el}
	class="vlist relative overflow-y-auto {chain ? 'overscroll-auto' : 'overscroll-contain'} {cls}"
	style={height != null ? `height:${height}px` : 'height:100%'}
	onscroll={() => el && (scrollTop = el.scrollTop)}
	role="list"
	aria-label={label}
	data-testid="virtual-list"
>
	<div class="relative w-full" style="height:{total}px">
		{#each rows as r (key ? key(r.item, r.index) : r.index)}
			<div
				role="listitem"
				class="absolute inset-x-0"
				style="top:{r.index * rowH}px;height:{rowH}px"
				data-index={r.index}
			>
				{@render children(r.item, r.index)}
			</div>
		{/each}
	</div>
</div>
