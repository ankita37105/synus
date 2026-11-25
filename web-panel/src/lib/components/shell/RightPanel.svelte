<script lang="ts">
	// The bot-first shell's one right region (design system v2). At ≥1024px it is a column beside
	// the chat (var(--panel-w), or `wide` = min(50%, 56rem) for previews) with a hairline left edge;
	// below that it is a bottom sheet over the overlay: drag handle, 85dvh cap, focus trap,
	// Escape / overlay click / drag-down close. Header: tabs (or a title, or a ‹ back drill-in),
	// an `actions` snippet, an optional gear and the » collapse button.
	// Spec: docs/design/components/RightPanel.md
	import type { Snippet } from 'svelte';
	import { tick } from 'svelte';
	import { fade, fly } from 'svelte/transition';
	import { dur, focusables, portal, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';
	import Icon, { ICONS } from '../Icon.svelte';
	import { DOCK_QUERY, countText, nextTabIndex, shouldCloseSheet, type PanelBack, type PanelMode, type PanelTab } from './panel';

	interface Props {
		tabs?: PanelTab[];
		/** id of the shown tab (bindable); falls back to the first tab */
		active?: string;
		/** shown or collapsed (bindable); the » / × button and Escape (sheet) set it to false */
		open?: boolean;
		/** header text when there are no tabs; also the panel's accessible name */
		title?: string;
		/** min(50%, 56rem) instead of --panel-w, for file and web previews */
		wide?: boolean;
		/** a drill-in sub-view: the header shows ‹ label instead of the tabs */
		back?: PanelBack;
		/** shows a gear button in the header */
		onsettings?: () => void;
		settingsLabel?: string;
		onclose?: () => void;
		/** auto = docked at ≥1024px, sheet below. Force one for previews and tests. */
		mode?: PanelMode;
		/** sheet only: position inside the nearest positioned parent instead of the viewport
		 * (no portal, page stays live). For the design kit's phone frame. */
		contained?: boolean;
		/** content for the active tab; gets the active tab id */
		children?: Snippet<[string]>;
		/** alternative to children: rendered with the active tab object */
		panel?: Snippet<[PanelTab]>;
		/** extra header buttons, left of the gear */
		actions?: Snippet;
		class?: string;
	}
	let {
		tabs = [],
		active = $bindable(''),
		open = $bindable(true),
		title,
		wide = false,
		back,
		onsettings,
		settingsLabel = 'Panel settings',
		onclose,
		mode = 'auto',
		contained = false,
		children,
		panel,
		actions,
		class: cls = ''
	}: Props = $props();

	const uid = `rp${Math.random().toString(36).slice(2, 9)}`;
	const name = $derived(title ?? (back ? back.label : 'Side panel'));

	// ---- docked vs sheet ----
	let desktop = $state(typeof matchMedia === 'undefined' ? true : matchMedia(DOCK_QUERY).matches);
	$effect(() => {
		if (mode !== 'auto' || typeof matchMedia === 'undefined') return;
		const mq = matchMedia(DOCK_QUERY);
		const on = () => (desktop = mq.matches);
		on();
		mq.addEventListener?.('change', on);
		return () => mq.removeEventListener?.('change', on);
	});
	const sheet = $derived(mode === 'sheet' || (mode === 'auto' && !desktop));

	// ---- tabs ----
	$effect(() => {
		if (tabs.length && !tabs.some((t) => t.id === active)) active = tabs[0].id;
	});
	const activeIndex = $derived(Math.max(0, tabs.findIndex((t) => t.id === active)));
	const activeTab = $derived<PanelTab | undefined>(tabs[activeIndex]);
	const showTabs = $derived(tabs.length > 0 && !back);
	const tabEls: HTMLButtonElement[] = $state([]);
	let tablist = $state<HTMLDivElement | null>(null);
	let backBtn = $state<HTMLButtonElement | null>(null);
	let root = $state<HTMLElement | null>(null);

	const isIcon = (n?: string): n is keyof typeof ICONS => !!n && n in ICONS;

	function select(i: number, focus = false) {
		const t = tabs[i];
		if (!t) return;
		active = t.id;
		if (focus) void tick().then(() => tabEls[i]?.focus());
	}
	function onTabKey(e: KeyboardEvent) {
		const at = tabEls.indexOf(document.activeElement as HTMLButtonElement);
		const next = nextTabIndex(e.key, at < 0 ? activeIndex : at, tabs.length);
		if (next < 0) return;
		e.preventDefault();
		select(next, true);
	}
	// keep the active tab visible when the row overflows (scrollLeft only: never scrolls the page)
	$effect(() => {
		const el = tabEls[activeIndex];
		const list = tablist;
		if (!el || !list || list.scrollWidth <= list.clientWidth) return;
		const l = el.offsetLeft - list.offsetLeft;
		const r = l + el.offsetWidth;
		if (l < list.scrollLeft) list.scrollLeft = l - 8;
		else if (r > list.scrollLeft + list.clientWidth) list.scrollLeft = r - list.clientWidth + 8;
	});

	// fade the edge that hides tabs (the scrollbar is hidden, so this is the only overflow hint)
	let fadeL = $state(false);
	let fadeR = $state(false);
	function measureTabs() {
		const list = tablist;
		if (!list) return;
		fadeL = list.scrollLeft > 2;
		fadeR = list.scrollLeft + list.clientWidth < list.scrollWidth - 2;
	}
	$effect(() => {
		const list = tablist;
		if (!list) return;
		void tabs.length;
		measureTabs();
		const ro = typeof ResizeObserver === 'function' ? new ResizeObserver(measureTabs) : null;
		ro?.observe(list);
		list.addEventListener('scroll', measureTabs, { passive: true });
		return () => {
			ro?.disconnect();
			list.removeEventListener('scroll', measureTabs);
		};
	});

	// drill-in / back out: move focus to the new header control when focus was in the panel
	let wasBack: boolean | null = null;
	$effect(() => {
		const now = !!back;
		if (wasBack === null || wasBack === now) {
			wasBack = now;
			return;
		}
		wasBack = now;
		const a = document.activeElement;
		if (!root || !(a === document.body || root.contains(a))) return;
		void tick().then(() => (now ? backBtn : tabEls[activeIndex])?.focus());
	});

	function close() {
		open = false;
		onclose?.();
	}

	// ---- sheet: modal behaviour ----
	let layer = $state<HTMLDivElement | null>(null);
	$effect(() => {
		if (!sheet || !open || !root) return;
		const node = root;
		const host = layer;
		const prev = document.activeElement as HTMLElement | null;
		if (!contained && host) registerModal(host);
		queueMicrotask(() => {
			const target = showTabs ? tabEls[activeIndex] : (back ? backBtn : null);
			(target ?? focusables(node)[0] ?? node).focus();
		});
		return () => {
			if (!contained && host) unregisterModal(host);
			prev?.focus?.();
		};
	});
	function onSheetKey(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.stopPropagation();
			if (back) back.onback();
			else close();
			return;
		}
		trapTab(e, root);
	}
	// docked: Escape inside a drill-in goes back (it never closes the docked column)
	function onDockKey(e: KeyboardEvent) {
		if (e.key === 'Escape' && back && !e.defaultPrevented) {
			e.stopPropagation();
			back.onback();
		}
	}

	function maybePortal(node: HTMLElement, on: boolean) {
		return on ? portal(node) : undefined;
	}

	// drag handle: follow the pointer down, close past the threshold or on a flick
	let dragY = $state(0);
	let dragging = $state(false);
	let startY = 0;
	let startT = 0;
	function dragStart(e: PointerEvent) {
		dragging = true;
		startY = e.clientY;
		startT = e.timeStamp;
		(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId);
	}
	function dragMove(e: PointerEvent) {
		if (dragging) dragY = Math.max(0, e.clientY - startY);
	}
	function dragEnd(e: PointerEvent) {
		if (!dragging) return;
		dragging = false;
		const shut = shouldCloseSheet(dragY, e.timeStamp - startT);
		dragY = 0;
		if (shut) close();
	}
</script>

{#snippet chevLeft()}
	<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m15 6-6 6 6 6" /></svg>
{/snippet}

{#snippet header()}
	<header class="flex h-12 shrink-0 items-center gap-1 border-b border-border pl-2 pr-1.5">
		{#if back}
			<button
				bind:this={backBtn}
				type="button"
				class="pressable inline-flex min-w-0 items-center gap-1 rounded-full pl-1.5 pr-3 text-label text-fg hover:bg-hover {sheet ? 'h-11' : 'h-8'}"
				data-testid="right-panel-back"
				aria-label="Back to {back.label}"
				onclick={() => back?.onback()}
			>
				{@render chevLeft()}<span class="truncate">{back.label}</span>
			</button>
			<span class="flex-1"></span>
		{:else if showTabs}
			<div
				bind:this={tablist}
				role="tablist"
				tabindex="-1"
				aria-label={name}
				aria-orientation="horizontal"
				class="rp-tabs flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto"
				class:fade-l={fadeL}
				class:fade-r={fadeR}
				data-overflow={fadeL || fadeR ? 'true' : undefined}
				onkeydown={onTabKey}
			>
				{#each tabs as t, i (t.id)}
					{@const sel = i === activeIndex}
					{@const n = countText(t.count)}
					<button
						bind:this={tabEls[i]}
						type="button"
						role="tab"
						id="{uid}-tab-{i}"
						aria-selected={sel}
						aria-controls="{uid}-body"
						tabindex={sel ? 0 : -1}
						data-testid="right-panel-tab"
						data-tab={t.id}
						class="pressable inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-sm font-medium {sheet ? 'h-11' : 'h-8'} {sel
							? 'bg-raised text-fg'
							: 'text-muted hover:bg-hover hover:text-fg'}"
						onclick={() => select(i)}
					>
						{#if isIcon(t.icon)}<Icon name={t.icon} size={14} />{/if}
						{t.label}
						{#if n}<span class="rounded-full px-1.5 text-micro tabular-nums {sel ? 'bg-active text-fg-2' : 'bg-surface text-subtle'}"><span aria-hidden="true">{n}</span><span class="sr-only">, {n} items</span></span>{/if}
					</button>
				{/each}
			</div>
		{:else}
			<h2 class="min-w-0 flex-1 truncate pl-2 text-label" id="{uid}-title">{title ?? ''}</h2>
		{/if}
		<div class="flex shrink-0 items-center gap-0.5">
			{@render actions?.()}
			{#if onsettings}
				<button
					type="button"
					class="pressable grid {sheet ? 'h-11 w-11' : 'h-8 w-8'} place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
					aria-label={settingsLabel}
					title={settingsLabel}
					data-testid="right-panel-settings"
					onclick={onsettings}
				>
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="3" /><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z" /></svg>
				</button>
			{/if}
			<button
				type="button"
				class="pressable grid {sheet ? 'h-11 w-11' : 'h-8 w-8'} place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label={sheet ? 'Close panel' : 'Hide panel'}
				title={sheet ? 'Close' : 'Hide panel'}
				data-testid="right-panel-close"
				onclick={close}
			>
				{#if sheet}
					<Icon name="x" size={16} />
				{:else}
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 7 5 5-5 5M13 7l5 5-5 5" /></svg>
				{/if}
			</button>
		</div>
	</header>
{/snippet}

{#snippet body()}
	<!-- tabindex=0 so the scrollable body is reachable by keyboard even when it holds no controls -->
	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<div
		id="{uid}-body"
		role={showTabs ? 'tabpanel' : 'region'}
		aria-labelledby={showTabs ? `${uid}-tab-${activeIndex}` : undefined}
		aria-label={showTabs ? undefined : name}
		tabindex="0"
		class="min-h-0 flex-1 overflow-y-auto overscroll-contain outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
		data-testid="right-panel-body"
	>
		{#if panel && activeTab}
			{@render panel(activeTab)}
		{:else}
			{@render children?.(activeTab?.id ?? active)}
		{/if}
	</div>
{/snippet}

{#if open}
	{#if sheet}
		<div
			bind:this={layer}
			use:maybePortal={!contained}
			class="{contained ? 'absolute' : 'fixed'} inset-0 z-panel flex flex-col justify-end"
			data-testid="right-panel-sheet"
		>
			<button
				type="button"
				tabindex="-1"
				aria-label="Close panel"
				class="absolute inset-0 cursor-default bg-overlay"
				data-testid="right-panel-overlay"
				onclick={close}
				transition:fade={{ duration: dur(160) }}
			></button>
			<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
			<div
				bind:this={root}
				role="dialog"
				aria-modal="true"
				aria-label={name}
				tabindex="-1"
				data-testid="right-panel"
				data-mode="sheet"
				class="relative flex min-h-[50%] flex-col overflow-hidden rounded-t-island border-t border-border bg-panel shadow-pop outline-none {contained
					? 'max-h-[85%]'
					: 'max-h-[85dvh]'} {wide ? (contained ? 'h-[85%]' : 'h-[85dvh]') : ''} {cls}"
				style:transform={dragY ? `translateY(${dragY}px)` : undefined}
				style:transition={dragging ? 'none' : `transform ${dur(160)}ms var(--ease)`}
				onkeydown={onSheetKey}
				transition:fly={{ y: 32, duration: dur(240) }}
			>
				<div
					class="flex h-5 shrink-0 cursor-grab touch-none items-center justify-center active:cursor-grabbing"
					aria-hidden="true"
					data-testid="right-panel-handle"
					onpointerdown={dragStart}
					onpointermove={dragMove}
					onpointerup={dragEnd}
					onpointercancel={dragEnd}
				>
					<span class="h-1 w-9 rounded-full bg-border-strong"></span>
				</div>
				{@render header()}
				{@render body()}
			</div>
		</div>
	{:else}
		<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
		<aside
			bind:this={root}
			aria-label={name}
			data-testid="right-panel"
			data-mode="docked"
			data-wide={wide || undefined}
			class="flex h-full min-h-0 shrink-0 flex-col border-l border-border bg-bg {wide
				? 'w-[min(50%,56rem)] min-w-[22rem]'
				: 'w-panel'} {cls}"
			onkeydown={onDockKey}
			in:fly={{ x: 12, duration: dur(160) }}
		>
			{@render header()}
			{@render body()}
		</aside>
	{/if}
{/if}

<style>
	.rp-tabs {
		scrollbar-width: none;
		scroll-behavior: smooth;
	}
	.rp-tabs::-webkit-scrollbar {
		display: none;
	}
	.rp-tabs.fade-r {
		mask-image: linear-gradient(to right, #000 calc(100% - 28px), transparent);
	}
	.rp-tabs.fade-l {
		mask-image: linear-gradient(to left, #000 calc(100% - 28px), transparent);
	}
	.rp-tabs.fade-l.fade-r {
		mask-image: linear-gradient(to right, transparent, #000 28px, #000 calc(100% - 28px), transparent);
	}
	@media (prefers-reduced-motion: reduce) {
		.rp-tabs {
			scroll-behavior: auto;
		}
	}
</style>
