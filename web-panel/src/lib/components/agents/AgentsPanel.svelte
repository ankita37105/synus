<script lang="ts">
	// Mission control for the subagents of one task. Header: one compact line of counts (usage is a
	// quiet tail), Pause all / Resume all, Stop all, New agent, full screen. Then filter tabs, search
	// and a grid/list toggle; agents are grouped by status, each showing its face and one finding
	// line; long lists render in pages. Selecting one opens AgentDetail (in place on side/sheet, as a
	// drawer next to the grid in full screen). The merged summary shows at the bottom once the task
	// is final. Status changes are announced politely, one sentence each.
	import { tick } from 'svelte';
	import type { AgentStatus, SubAgent } from '$lib/api/types';
	import type { DotState } from './meta';
	import VirtualList from '../VirtualList.svelte';
	import { agents, agentsPanel, type AgentFilter } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { focusables, trapTab } from '$lib/util/a11y';
	import { duration } from '$lib/util/time';
	import Button from '../Button.svelte';
	import Modal from '../Modal.svelte';
	import Dot from '../Dot.svelte';
	import Icon from '../Icon.svelte';
	import AgentCard from './AgentCard.svelte';
	import AgentDetail from './AgentDetail.svelte';
	import AgentFace from './AgentFace.svelte';
	import MergedSummary from './MergedSummary.svelte';
	import SpawnAgentModal from './SpawnAgentModal.svelte';
	import { sweepModal } from './meta';
	import { STATUS, STATUS_ORDER, elapsedMs, fmtCost, fmtTokens, isFinal, isTaskOpen, matches, plainStatus, statusSentence } from './meta';

	interface Props {
		taskId: string;
		layout: 'side' | 'sheet' | 'full';
		onclose: () => void;
	}
	let { taskId, layout, onclose }: Props = $props();

	const uid = `ap${Math.random().toString(36).slice(2, 9)}`;
	let root = $state<HTMLElement | null>(null);

	const task = $derived(live.tasks[taskId]);
	const taskOpen = $derived(isTaskOpen(task));
	const supported = $derived(agents.supported[taskId] !== false);
	const all = $derived(agents.list(taskId));
	const sum = $derived(agents.summary(taskId));
	const needs = $derived(agents.needsUser(taskId));
	const allPaused = $derived(!!agents.allPaused[taskId]);
	const busyAll = $derived(agents.busy[`${taskId}/*`] ?? '');
	const hermes = $derived(all.filter((a) => a.kind !== 'task'));
	const openCount = $derived(all.filter((a) => !isFinal(a.status)).length);
	// legacy servers stream agents (subagent_delta) without any controls
	const legacy = $derived(hermes.length > 0 && hermes.every((a) => !a.can.length) && hermes.some((a) => !isFinal(a.status)));

	// ---- filters, search, view ----
	let query = $state('');
	let userView = $state<'grid' | 'list' | null>(null);
	const view = $derived(userView ?? (layout === 'full' ? 'grid' : 'list'));
	const FILTERS = $derived<{ value: AgentFilter; label: string; count: number }[]>([
		{ value: 'all', label: 'All', count: sum.total },
		{ value: 'active', label: 'Active', count: sum.running + sum.queued + sum.paused + sum.waiting },
		{ value: 'needs_you', label: 'Needs you', count: sum.waiting },
		{ value: 'done', label: 'Done', count: sum.done },
		{ value: 'failed', label: 'Failed', count: sum.failed + sum.stopped }
	]);
	const shown = $derived(agents.list(taskId, agentsPanel.filter).filter((a) => matches(a, query)));
	type FlatItem =
		| { type: 'head'; key: string; label: string; dot: DotState; count: number; first: boolean }
		| { type: 'agent'; key: string; agent: SubAgent; firstInGroup: boolean; lastInGroup: boolean };
	// past GROUP_AT agents with helpers-of-helpers or delegated tasks, group by who started them
	// (parent agent / server) instead of by status; past VIRTUAL_AT the list view renders only the
	// rows on screen (VirtualList); the grid keeps paging (cards have no fixed height)
	const GROUP_AT = 20;
	const VIRTUAL_AT = 40;
	const ROW_H = 52;
	let userGroup = $state<'status' | 'owner' | null>(null);
	const canOwner = $derived(shown.length > GROUP_AT && shown.some((a) => !!a.parent_id || a.kind === 'task'));
	const groupBy = $derived(canOwner ? (userGroup ?? 'owner') : 'status');
	const virtual = $derived(view === 'list' && shown.length > VIRTUAL_AT);
	// long grids (hundreds of helpers) render in pages: the first PAGE agents, then "Show more"
	const PAGE = 120;
	let limit = $state(PAGE);
	$effect(() => {
		void query;
		void agentsPanel.filter;
		limit = PAGE;
	});
	const RANK = new Map(STATUS_ORDER.map((s, i) => [s, i]));
	const nodeName = (id: string | undefined) => (id ? app.nodes.find((n) => n.id === id)?.name : undefined);
	/** one pass, O(n): the groups of the current list in display order */
	const groupsOf = $derived.by(() => {
		const groups = new Map<string, { label: string; dot: DotState; items: SubAgent[] }>();
		if (groupBy === 'status') {
			for (const s of STATUS_ORDER) groups.set(s, { label: STATUS[s].label, dot: STATUS[s].dot, items: [] });
			for (const a of shown) groups.get(a.status)?.items.push(a);
		} else {
			const byId = new Map(all.map((a) => [a.id, a]));
			for (const a of shown) {
				let k: string;
				let label: string;
				if (a.kind === 'task') {
					const node = live.tasks[a.id]?.node_id;
					k = `n:${node ?? ''}`;
					label = nodeName(node) ? `Delegated on ${nodeName(node)}` : 'Delegated tasks';
				} else if (a.parent_id && byId.has(a.parent_id)) {
					k = `p:${a.parent_id}`;
					label = `Started by ${byId.get(a.parent_id)!.name}`;
				} else {
					k = 'root';
					label = `Started by ${app.agentName}`;
				}
				let g = groups.get(k);
				if (!g) groups.set(k, (g = { label, dot: 'idle', items: [] }));
				g.items.push(a);
			}
			for (const g of groups.values()) {
				g.items.sort((x, y) => (RANK.get(x.status) ?? 9) - (RANK.get(y.status) ?? 9));
				const top = g.items[0]?.status;
				g.dot = top ? STATUS[top].dot : 'idle';
			}
		}
		return [...groups.entries()].filter(([, g]) => g.items.length);
	});
	const flat = $derived.by(() => {
		const out: FlatItem[] = [];
		let budget = virtual ? Infinity : limit;
		for (const [k, g] of groupsOf) {
			if (budget <= 0) break;
			const items = budget === Infinity ? g.items : g.items.slice(0, budget);
			budget -= items.length;
			out.push({ type: 'head', key: `h:${k}`, label: g.label, dot: g.dot, count: g.items.length, first: !out.length });
			items.forEach((a, i) => out.push({ type: 'agent', key: `a:${a.id}`, agent: a, firstInGroup: i === 0, lastInGroup: i === items.length - 1 }));
		}
		return out;
	});
	const hiddenCount = $derived(virtual ? 0 : Math.max(0, shown.length - limit));
	const usage = $derived(
		[sum.tokens_in + sum.tokens_out ? `${fmtTokens(sum.tokens_in + sum.tokens_out)} tokens` : '', sum.cost_usd ? fmtCost(sum.cost_usd) : ''].filter(Boolean).join(' · ')
	);

	const selected = $derived(agentsPanel.taskId === taskId ? agentsPanel.selectedId : null);
	const selectedExists = $derived(!!selected && all.some((a) => a.id === selected));
	const drawer = $derived(layout === 'full' && !!selected);

	function select(a: SubAgent) {
		agentsPanel.show(taskId, a.id);
	}
	async function back() {
		const id = selected;
		agentsPanel.select(null);
		await tick();
		// keep keyboard focus where the user was: the card they opened
		root?.querySelector<HTMLElement>(`[data-agent-id="${id ?? ''}"] button`)?.focus();
	}

	// ---- bulk controls ----
	let confirmStopAll = $state(false);
	let spawnOpen = $state(false);
	let stoppingAll = $state(false);
	$effect(() => () => sweepModal(uid));
	const bulkWhy = $derived(
		!taskOpen
			? 'The task has finished.'
			: !supported
				? 'This task runs where agents cannot be controlled (Synus cloud or an older server).'
				: legacy
					? 'This server reports agents but not controls. Update Synus on the server to control them.'
					: ''
	);
	const pauseWhy = $derived(bulkWhy || (!allPaused && !openCount ? 'No agent is running.' : ''));
	const stopWhy = $derived(bulkWhy || (!openCount ? 'No agent is running.' : ''));
	const spawnWhy = $derived(
		!taskOpen
			? 'The task has finished, so it cannot take new agents. Send a new message instead.'
			: !supported || legacy
				? bulkWhy
				: ''
	);

	// ---- announcements: one sentence per status change, never per token ----
	let announce = $state('');
	const seen = new Map<string, AgentStatus>();
	let primed = false;
	$effect(() => {
		const lines: string[] = [];
		for (const a of all) {
			const before = seen.get(a.id);
			seen.set(a.id, a.status);
			if (!primed || before === a.status) continue;
			if (before === undefined) {
				lines.push(`${a.name} started.`);
				continue;
			}
			// running <-> queued churn is noise; everything else is worth one sentence
			if (a.status === 'running' && before === 'queued') lines.push(`${a.name} started.`);
			else if (a.status === 'running' && before === 'waiting') lines.push(`${a.name} is running again.`);
			else if (a.status === 'running' && before === 'paused') lines.push(`${a.name} resumed.`);
			else if (a.status !== 'running') lines.push(statusSentence(a));
		}
		primed = true;
		if (lines.length) announce = lines.slice(-3).join(' ');
	});

	// ---- keyboard: Escape backs out of a detail, then closes; the sheet traps Tab like a modal ----
	function onkey(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			if (document.querySelector('[role="dialog"][aria-modal="true"]')) return; // a modal on top handles it
			e.stopPropagation();
			if (selected) void back();
			else onclose();
			return;
		}
		if (layout === 'sheet') trapTab(e, root);
	}
	$effect(() => {
		if (layout !== 'sheet' || !root) return;
		const prev = document.activeElement as HTMLElement | null;
		queueMicrotask(() => root && focusables(root)[0]?.focus());
		return () => prev?.focus?.();
	});


	const title = $derived(task?.title ? (task.title.length > 70 ? `${task.title.slice(0, 69)}…` : task.title) : 'This task');
</script>

{#snippet row(a: SubAgent)}
	{@const st = STATUS[a.status]}
	{@const nFiles = a.files.filter((f) => f.action === 'written').length}
	<button
		type="button"
		class="pressable flex h-full w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-surface {selected === a.id ? 'bg-surface' : ''}"
		aria-current={selected === a.id ? 'true' : undefined}
		aria-label="{a.name}: {st.label}"
		onclick={() => select(a)}
	>
		<AgentFace id={a.id} name={a.name} status={a.status} size={24} cut="var(--bg)" />
		<span class="min-w-0 flex-1">
			<span class="flex items-center gap-2">
				<span class="truncate text-sm font-medium">{a.name}</span>
				{#if a.status === 'waiting'}<span class="text-xs text-waiting">Needs you</span>{/if}
			</span>
			<span class="block truncate text-xs {a.status === 'running' ? 'shimmer' : a.status === 'failed' ? 'text-danger' : a.status === 'done' ? 'text-muted' : 'text-subtle'}" title={a.goal || undefined}>
				{plainStatus(a)}
			</span>
		</span>
		{#if nFiles}<span class="inline-flex shrink-0 items-center gap-0.5 text-xs tabular-nums text-subtle" title="{nFiles} {nFiles === 1 ? 'file' : 'files'} written"><Icon name="file" size={11} />{nFiles}</span>{/if}
		<span class="shrink-0 text-xs tabular-nums text-subtle">{isFinal(a.status) && a.started_at ? duration(elapsedMs(a, Date.now())) : st.label}</span>
	</button>
{/snippet}

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<section
	bind:this={root}
	class="flex h-full min-h-0 flex-col bg-bg {layout === 'sheet' ? 'rounded-t-xl' : ''}"
	aria-labelledby="{uid}-title"
	aria-describedby="{uid}-desc"
	role={layout === 'sheet' ? 'dialog' : 'region'}
	aria-modal={layout === 'sheet' ? 'true' : undefined}
	onkeydown={onkey}
	data-testid="agents-panel"
	data-layout={layout}
>
	<div class="sr-only" role="status" aria-live="polite" aria-atomic="true" data-testid="agents-announcer">{announce}</div>

	<!-- header -->
	<header class="flex flex-col gap-2.5 border-b border-border px-4 pb-2.5 pt-3">
		<div class="flex items-center gap-2">
			<div class="min-w-0 flex-1">
				<h2 class="flex items-center gap-2 text-sm font-semibold text-fg" id="{uid}-title">
					Agents
					{#if needs.length}<span class="inline-flex items-center gap-1 rounded-full border border-[color:var(--st-waiting)] px-2 py-px text-xs font-normal text-waiting"><Dot state="waiting" size={6} /> {needs.length} {needs.length === 1 ? 'needs' : 'need'} you</span>{/if}
				</h2>
				<p class="truncate text-xs text-subtle" id="{uid}-desc" title={task?.title}>{title}</p>
			</div>
			<Button variant="ghost" size="sm" icon label={layout === 'full' ? 'Exit full screen' : 'Full screen'} onclick={() => agentsPanel.setFull(layout !== 'full')}>
				<Icon name={layout === 'full' ? 'zoom-out' : 'zoom-in'} size={15} />
			</Button>
			<Button variant="ghost" size="sm" icon label="Close agent panel" onclick={onclose}><Icon name="x" size={15} /></Button>
		</div>

		<!-- one compact line of counts; usage (tokens, cost) is a quiet tail, not a wall -->
		<dl class="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-xs tabular-nums text-muted" data-testid="agents-summary">
			<div class="flex gap-1"><dt class="sr-only">Total</dt><dd><span class="text-fg">{sum.total}</span> {sum.total === 1 ? 'agent' : 'agents'}</dd></div>
			{#each [{ n: sum.running, label: 'running', dot: 'running' as const, pulse: true }, { n: sum.queued, label: 'queued', dot: 'idle' as const, pulse: false }, { n: sum.paused, label: 'paused', dot: 'waiting' as const, pulse: false }, { n: sum.done, label: 'done', dot: 'done' as const, pulse: false }, { n: sum.failed, label: 'failed', dot: 'error' as const, pulse: false }, { n: sum.stopped, label: 'stopped', dot: 'idle' as const, pulse: false }].filter((c) => c.n) as c (c.label)}
				<div class="flex items-center gap-1"><Dot state={c.dot} pulse={c.pulse} size={6} /><dt class="sr-only">{c.label}</dt><dd>{c.n} {c.label}</dd></div>
			{/each}
			{#if usage}<div class="ml-auto flex gap-1 text-subtle"><dt class="sr-only">Usage</dt><dd title="{sum.tokens_in} tokens in, {sum.tokens_out} out" data-testid="agents-usage">{usage}</dd></div>{/if}
		</dl>

		<div class="flex flex-wrap items-center gap-1" role="group" aria-label="All agents">
			{#each [allPaused ? { id: 'resume', label: 'Resume all', why: bulkWhy, busy: busyAll === 'resume_all', run: () => agents.resumeAll(taskId) } : { id: 'pause', label: 'Pause all', why: pauseWhy, busy: busyAll === 'pause_all', run: () => agents.pauseAll(taskId) }, { id: 'stop', label: 'Stop all', why: stopWhy, busy: busyAll === 'stop_all', run: () => (confirmStopAll = true) }, { id: 'spawn', label: 'New agent', why: spawnWhy, busy: busyAll === 'spawn', run: () => (spawnOpen = true) }] as b (b.id)}
				<button
					type="button"
					class="pressable inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-xs font-medium {b.why
						? 'cursor-not-allowed text-subtle opacity-50'
						: b.id === 'stop'
							? 'text-danger hover:bg-hover'
							: b.id === 'spawn'
								? 'bg-inverse text-on-inverse hover:opacity-85'
								: 'text-muted hover:bg-hover hover:text-fg'} {b.id === 'spawn' ? 'ml-auto' : ''}"
					aria-disabled={b.why || busyAll ? 'true' : undefined}
					aria-describedby={b.why ? `${uid}-why-${b.id}` : undefined}
					title={b.why || undefined}
					data-testid="agents-{b.id}-all"
					onclick={() => {
						if (b.why || busyAll) return;
						void b.run();
					}}
				>
					{#if b.busy}<span class="h-3 w-3 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true"></span>{:else if b.id === 'spawn'}<Icon name="plus" size={13} />{:else if b.id === 'stop'}<Icon name="stop" size={12} />{:else}<svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">{#if b.id === 'pause'}<rect x="6" y="5" width="4" height="14" rx="1.2" /><rect x="14" y="5" width="4" height="14" rx="1.2" />{:else}<path d="M8 5.5v13a1 1 0 0 0 1.5.86l10.5-6.5a1 1 0 0 0 0-1.72L9.5 4.64A1 1 0 0 0 8 5.5z" />{/if}</svg>{/if}
					{b.label}
				</button>
				{#if b.why}<span id="{uid}-why-{b.id}" class="sr-only">{b.why}</span>{/if}
			{/each}
		</div>

		{#if allPaused && taskOpen}
			<p class="rounded-md border border-border bg-surface px-3 py-2 text-xs text-muted" data-testid="agents-all-paused">All agents are paused. New agents wait in the queue until you resume.</p>
		{/if}
		{#if !supported}
			<p class="rounded-md border border-border bg-surface px-3 py-2 text-xs text-muted" data-testid="agents-unsupported">This task runs where subagents cannot be controlled (Synus cloud or an older server). Delegated tasks can still be stopped.</p>
		{:else if legacy}
			<p class="rounded-md border border-border bg-surface px-3 py-2 text-xs text-muted" data-testid="agents-legacy">This server shows its agents but cannot control them yet. Update Synus on the server to pause, message or retry agents.</p>
		{/if}
	</header>

	<div class="flex min-h-0 flex-1">
		<!-- list / grid -->
		<div class="flex min-h-0 min-w-0 flex-1 flex-col {selected && layout !== 'full' && selectedExists ? 'hidden' : ''}">
			<div class="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2">
				<div role="group" aria-label="Filter agents" class="flex max-w-full gap-0.5 overflow-x-auto">
					{#each FILTERS as f (f.value)}
						<button
							type="button"

							aria-pressed={agentsPanel.filter === f.value}
							class="pressable inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-full px-2.5 text-sm {agentsPanel.filter === f.value ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}"
							data-testid="agents-filter-{f.value}"
							onclick={() => (agentsPanel.filter = f.value)}
						>
							{f.label}{#if f.count}<span class="text-xs tabular-nums {f.value === 'needs_you' ? 'text-waiting' : 'text-subtle'}">{f.count}</span>{/if}
						</button>
					{/each}
				</div>
				<div class="ml-auto flex items-center gap-1.5">
					<label class="relative">
						<span class="sr-only">Search agents</span>
						<Icon name="search" size={13} class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-subtle" />
						<input
							type="search"
							bind:value={query}
							placeholder="Search"
							class="h-7 w-32 rounded-full border border-border bg-transparent pl-7 pr-2.5 text-[16px] text-fg md:text-sm placeholder:text-subtle focus:w-44 focus:border-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-accent"
							data-testid="agents-search"
						/>
					</label>
					{#if canOwner}
						<button
							type="button"
							class="pressable inline-flex h-7 items-center whitespace-nowrap rounded-full px-2.5 text-xs text-muted hover:bg-hover hover:text-fg"
							title={groupBy === 'owner' ? 'Grouped by who started them. Group by status instead.' : 'Grouped by status. Group by who started them instead.'}
							data-testid="agents-group"
							onclick={() => (userGroup = groupBy === 'owner' ? 'status' : 'owner')}
						>
							{groupBy === 'owner' ? 'By owner' : 'By status'}
						</button>
					{/if}
					<div class="inline-flex rounded-full border border-border p-0.5" role="group" aria-label="View">
						<button type="button" class="grid h-6 w-6 place-items-center rounded-full {view === 'grid' ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}" aria-pressed={view === 'grid'} title="Cards" aria-label="Show as cards" onclick={() => (userView = 'grid')}>
							<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><rect x="3" y="3" width="7" height="7" rx="1.5" /><rect x="14" y="3" width="7" height="7" rx="1.5" /><rect x="3" y="14" width="7" height="7" rx="1.5" /><rect x="14" y="14" width="7" height="7" rx="1.5" /></svg>
						</button>
						<button type="button" class="grid h-6 w-6 place-items-center rounded-full {view === 'list' ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}" aria-pressed={view === 'list'} title="List" aria-label="Show as a list" onclick={() => (userView = 'list')}>
							<Icon name="menu" size={12} />
						</button>
					</div>
				</div>
			</div>

			<div class="min-h-0 flex-1 overflow-y-auto px-4 py-3">
				{#if !all.length}
					<div class="py-10 text-center" data-testid="agents-empty">
						<p class="text-label">No agents yet</p>
						<p class="mx-auto mt-1 max-w-sm text-sm text-muted">When {app.agentName} splits this task into parallel work, each agent shows here with its steps, output and controls.</p>
					</div>
				{:else if !shown.length}
					<p class="py-8 text-center text-sm text-muted" data-testid="agents-none-match">
						No agents match{query ? ` "${query}"` : ''}. <button type="button" class="text-accent hover:underline" onclick={() => { query = ''; agentsPanel.filter = 'all'; }}>Show all</button>
					</p>
				{:else if virtual}
					<!-- hundreds of helpers: only the rows on screen are in the DOM (fixed row height) -->
					<div class="h-full min-h-[240px]" data-testid="agents-virtual" style="max-height:{flat.length * ROW_H}px">
						<VirtualList items={flat} itemHeight={ROW_H} overscan={8} key={(it) => it.key} label="Agents">
							{#snippet children(item: FlatItem)}
								{#if item.type === 'head'}
									<div class="flex items-end pb-1.5" style="height:{ROW_H}px">
										<h3 class="eyebrow flex items-center gap-1.5"><Dot state={item.dot} pulse={false} size={6} /> {item.label} <span class="tabular-nums">{item.count}</span></h3>
									</div>
								{:else}
									<div style="height:{ROW_H}px" class="overflow-hidden border-x border-b border-border {item.firstInGroup ? 'rounded-t-lg border-t' : ''} {item.lastInGroup ? 'rounded-b-lg' : ''}" data-agent-id={item.agent.id} data-testid="agent-row" data-status={item.agent.status}>
										{@render row(item.agent)}
									</div>
								{/if}
							{/snippet}
						</VirtualList>
					</div>
				{:else}
					<!-- one flat keyed list (headers + agents) so a card that changes status moves instead of remounting -->
					<ul
						class={view === 'grid'
							? `grid gap-2.5 ${layout === 'full' ? (drawer ? 'grid-cols-1 xl:grid-cols-2' : 'grid-cols-1 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4') : 'grid-cols-1'}`
							: 'flex flex-col'}
						aria-label="Agents"
					>
						{#each flat as item (item.key)}
							{#if item.type === 'head'}
								<li class="col-span-full {item.first ? '' : 'mt-3'} {view === 'list' ? 'mb-1.5' : ''}">
									<h3 class="eyebrow flex items-center gap-1.5">
										<Dot state={item.dot} pulse={false} size={6} /> {item.label} <span class="tabular-nums">{item.count}</span>
									</h3>
								</li>
							{:else if view === 'grid'}
								<li><AgentCard agent={item.agent} selected={selected === item.agent.id} onselect={() => select(item.agent)} /></li>
							{:else}
								<li
									data-agent-id={item.agent.id}
									data-testid="agent-row"
									data-status={item.agent.status}
									class="overflow-hidden border-x border-b border-border {item.firstInGroup ? 'rounded-t-lg border-t' : ''} {item.lastInGroup ? 'rounded-b-lg' : ''}"
								>
									{@render row(item.agent)}
								</li>
							{/if}
						{/each}
					</ul>
					{#if hiddenCount}
						<div class="mt-3 text-center">
							<button type="button" class="pressable rounded-full px-3 py-1 text-sm text-muted hover:bg-hover hover:text-fg" data-testid="agents-more" onclick={() => (limit += PAGE * 2)}>
								Show {Math.min(hiddenCount, PAGE * 2)} more <span class="text-subtle">of {hiddenCount}</span>
							</button>
						</div>
					{/if}
				{/if}

				{#if !taskOpen && all.length}
					<div class="mt-6 border-t border-border pt-4"><MergedSummary {taskId} /></div>
				{/if}
			</div>
		</div>

		<!-- detail: in place on side/sheet, a drawer beside the grid in full screen -->
		{#if selected && selectedExists}
			<div class="flex min-h-0 min-w-0 flex-col {layout === 'full' ? 'w-full max-w-[520px] shrink-0 border-l border-border' : 'flex-1'}">
				{#key selected}
					<AgentDetail {taskId} agentId={selected} onback={back} />
				{/key}
			</div>
		{/if}
	</div>
</section>

<Modal open={confirmStopAll} title="Stop all agents?" width="max-w-md" onclose={() => (confirmStopAll = false)}>
	<span data-modal-owner={uid} hidden></span>
	<p class="text-base text-muted">Every agent of this task stops now. {app.agentName} keeps going and merges what they finished. To stop everything, use Stop on the task instead.</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (confirmStopAll = false)}>Cancel</Button>
		<Button
			variant="danger"
			loading={stoppingAll}
			onclick={async () => {
				stoppingAll = true;
				try {
					await agents.stopAll(taskId);
				} finally {
					stoppingAll = false;
					confirmStopAll = false;
				}
			}}>Stop all agents</Button
		>
	{/snippet}
</Modal>

{#if spawnOpen}
	<SpawnAgentModal {taskId} open={spawnOpen} onclose={() => (spawnOpen = false)} />
{/if}
