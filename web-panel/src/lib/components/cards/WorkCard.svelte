<script module lang="ts">
	import { createSubscriber } from 'svelte/reactivity';
	import type { WorkState } from '$lib/bots/types';

	/** pill text per state: words carry the status, colour only backs it up */
	export const WORK_LABEL: Record<WorkState, string> = {
		queued: 'Queued',
		running: 'Running',
		waiting: 'Needs you',
		done: 'Done',
		failed: 'Failed',
		stopped: 'Stopped'
	};

	/** "12s", "4m 05s", "1h 05m"; '' for nothing */
	export function elapsedText(msTotal: number): string {
		if (!(msTotal > 0)) return '';
		const s = Math.floor(msTotal / 1000);
		if (s < 60) return `${s}s`;
		const m = Math.floor(s / 60);
		if (m < 60) return `${m}m ${String(s % 60).padStart(2, '0')}s`;
		return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, '0')}m`;
	}

	/** detail longer than this gets "More" when the browser cannot measure the clamp (tests, SSR) */
	const LONG_DETAIL = 180;

	// ONE shared 1s clock for every running card on the page: it starts when the first running card
	// reads it and stops when the last one goes away (createSubscriber tracks the readers).
	let nowMs = Date.now();
	const tick = createSubscriber((update) => {
		nowMs = Date.now();
		const id = setInterval(() => {
			nowMs = Date.now();
			update();
		}, 1000);
		return () => clearInterval(id);
	});
	function liveNow(): number {
		tick();
		return nowMs;
	}
</script>

<script lang="ts">
	// v2 "a job someone is doing": a helper, a delegated task, a routine run, a mission cycle or a
	// PR. Who (small avatar), what (title), state (pill), where · stats · time, an optional detail
	// that clamps to 3 lines, optional actions and an optional custom body (children).
	import type { Snippet } from 'svelte';
	import type { BotLook, WorkItem } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';

	interface Props {
		item: WorkItem;
		/** who is doing it; no avatar when absent */
		bot?: { name: string; look: BotLook };
		/** single row for lists (no detail, actions or body) */
		compact?: boolean;
		/** 0..1: thin progress bar along the bottom edge */
		progress?: number;
		/** an action pill was pressed: its `value` */
		onaction?: (value: string) => void;
		/** compact rows only: the whole row opens the job */
		onopen?: () => void;
		/** custom body under the detail (findings list, image strip…) */
		children?: Snippet;
		class?: string;
	}
	let { item, bot, compact = false, progress, onaction, onopen, children, class: cls = '' }: Props = $props();

	const label = $derived(WORK_LABEL[item.state] ?? item.state);
	const live = $derived(item.state === 'running');

	const startMs = $derived(item.startedAt ? Date.parse(item.startedAt) : NaN);
	const endMs = $derived(item.finishedAt ? Date.parse(item.finishedAt) : NaN);
	const elapsed = $derived.by(() => {
		if (Number.isNaN(startMs)) return '';
		if (!Number.isNaN(endMs)) return elapsedText(endMs - startMs);
		if (!live) return '';
		return elapsedText(liveNow() - startMs);
	});
	const meta = $derived([item.where, item.stats, elapsed].filter(Boolean) as string[]);

	const pct = $derived(
		progress == null || Number.isNaN(progress) ? null : Math.round(Math.min(1, Math.max(0, progress)) * 100)
	);

	// detail clamp: "More" only when the 3-line clamp actually cuts text
	let expanded = $state(false);
	let detailEl = $state<HTMLParagraphElement | null>(null);
	let overflows = $state<boolean | null>(null);
	$effect(() => {
		const el = detailEl;
		void item.detail;
		if (!el || expanded) return;
		const measure = () => {
			// jsdom/SSR report 0 heights: fall back to a length rule
			overflows = el.clientHeight > 0 ? el.scrollHeight > el.clientHeight + 1 : null;
		};
		measure();
		if (typeof ResizeObserver === 'undefined') return;
		const ro = new ResizeObserver(measure);
		ro.observe(el);
		return () => ro.disconnect();
	});
	const canExpand = $derived(
		!!item.detail && (expanded || (overflows ?? item.detail.length > LONG_DETAIL))
	);

	const uid = $props.id();

	const pillTone: Record<string, string> = {
		queued: 'bg-raised text-subtle',
		running: 'bg-running-soft text-running',
		waiting: 'bg-waiting-soft text-waiting',
		done: 'bg-done-soft text-done',
		failed: 'bg-danger-soft text-danger',
		stopped: 'bg-raised text-muted'
	};
</script>

{#snippet pill()}
	<span
		class="inline-flex h-6 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-meta font-medium {pillTone[
			item.state
		] ?? pillTone.queued}"
		data-testid="work-pill"
		data-state={item.state}
		aria-live="polite"
	>
		{#if item.state === 'running'}
			<svg class="wc-spin" width="11" height="11" viewBox="0 0 24 24" fill="none" aria-hidden="true">
				<circle cx="12" cy="12" r="9" stroke="currentColor" stroke-opacity="0.25" stroke-width="3" />
				<path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" stroke-width="3" stroke-linecap="round" />
			</svg>
		{:else if item.state === 'waiting'}
			<span class="wc-pulse inline-block h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true"></span>
		{:else if item.state === 'done'}
			<Icon name="check" size={12} class="stroke-[2.5]" />
		{:else if item.state === 'failed'}
			<Icon name="alert" size={12} />
		{:else if item.state === 'stopped'}
			<span class="inline-block h-1.5 w-1.5 rounded-[2px] bg-current" aria-hidden="true"></span>
		{:else}
			<span class="inline-block h-1.5 w-1.5 rounded-full border border-current" aria-hidden="true"></span>
		{/if}
		<span>{label}</span>
	</span>
{/snippet}

{#snippet bar()}
	{#if pct != null}
		<div
			class="absolute inset-x-0 bottom-0 h-[3px] bg-border"
			role="progressbar"
			aria-label="{item.title} progress"
			aria-valuemin={0}
			aria-valuemax={100}
			aria-valuenow={pct}
			data-testid="work-progress"
		>
			<div
				class="h-full rounded-r-full transition-[width] duration-slow ease-out {item.state === 'failed'
					? 'bg-danger'
					: item.state === 'done'
						? 'bg-done'
						: 'bg-running'}"
				style="width:{pct}%"
			></div>
		</div>
	{/if}
{/snippet}

{#snippet compactRow()}
	{#if bot}
		<span class="shrink-0" aria-hidden="true"><BotAvatar look={bot.look} size="sm" /></span>
	{/if}
	<span class="flex min-w-0 flex-1 items-baseline gap-2">
		<span class="min-w-0 truncate text-sm font-medium text-fg" title={item.title}>{item.title}</span>
		{#if meta.length}
			<span class="meta hidden min-w-0 shrink truncate text-micro sm:inline" data-testid="work-meta"
				>{meta.join(' · ')}</span
			>
		{/if}
	</span>
	{@render pill()}
	{@render bar()}
{/snippet}

{#if compact && onopen}
	<button
		type="button"
		onclick={onopen}
		class="pressable relative flex w-full min-w-0 items-center gap-2.5 overflow-hidden rounded-card border border-border bg-transparent px-3 py-2 text-left hover:bg-surface {cls}"
		data-testid="work-card"
		data-variant="compact"
		data-state={item.state}
		aria-label="{item.title}{bot ? `, ${bot.name}` : ''}, {label}"
	>
		{@render compactRow()}
	</button>
{:else if compact}
	<div
		class="relative flex w-full min-w-0 items-center gap-2.5 overflow-hidden rounded-card border border-border px-3 py-2 {cls}"
		data-testid="work-card"
		data-variant="compact"
		data-state={item.state}
	>
		{@render compactRow()}
	</div>
{:else}
	<article
		class="relative flex min-w-0 flex-col gap-2 overflow-hidden rounded-card border bg-surface p-3.5 {item.state ===
		'waiting'
			? 'border-[color:var(--st-waiting)]'
			: 'border-border'} {cls}"
		data-testid="work-card"
		data-variant="default"
		data-state={item.state}
		aria-labelledby="{uid}-title"
	>
		<header class="flex min-w-0 items-start gap-2.5">
			{#if bot}
				<span class="mt-px shrink-0" title={bot.name}>
					<BotAvatar look={bot.look} size="sm" label={bot.name} />
				</span>
			{/if}
			<div class="min-w-0 flex-1">
				<h3
					id="{uid}-title"
					class="line-clamp-2 break-words text-label text-fg sm:line-clamp-1"
					title={item.title}
				>
					{item.title}
				</h3>
				{#if meta.length}
					<p class="meta mt-0.5 truncate" data-testid="work-meta">
						{meta.join(' · ')}
					</p>
				{/if}
			</div>
			{@render pill()}
		</header>

		{#if item.detail}
			<div class="min-w-0">
				<p
					bind:this={detailEl}
					id="{uid}-detail"
					class="whitespace-pre-line break-words text-sm text-fg-2 {expanded ? '' : 'line-clamp-3'}"
					data-testid="work-detail"
				>
					{item.detail}
				</p>
				{#if canExpand}
					<button
						type="button"
						class="pressable mt-0.5 rounded-sm text-meta font-medium text-muted hover:text-fg"
						aria-expanded={expanded}
						aria-controls="{uid}-detail"
						data-testid="work-more"
						onclick={() => (expanded = !expanded)}
					>
						{expanded ? 'Less' : 'More'}
					</button>
				{/if}
			</div>
		{/if}

		{#if children}
			<div class="min-w-0">{@render children()}</div>
		{/if}

		{#if item.actions?.length}
			<div class="flex flex-wrap gap-2 pt-1" data-testid="work-actions">
				{#each item.actions as a (a.value)}
					<button
						type="button"
						class="pressable inline-flex h-8 items-center rounded-full px-3.5 text-sm font-medium {a.primary
							? 'bg-inverse text-on-inverse hover:opacity-90'
							: 'border border-border-strong text-fg hover:bg-hover'}"
						data-testid="work-action"
						data-value={a.value}
						onclick={() => onaction?.(a.value)}
					>
						{a.label}
					</button>
				{/each}
			</div>
		{/if}
		{@render bar()}
	</article>
{/if}

<style>
	.wc-spin {
		animation: wc-spin 0.9s linear infinite;
	}
	.wc-pulse {
		animation: pulse-dot 1.6s ease-in-out infinite;
	}
	@keyframes wc-spin {
		to {
			transform: rotate(360deg);
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.wc-spin,
		.wc-pulse {
			animation: none;
		}
	}
</style>
