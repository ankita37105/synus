<script lang="ts">
	// One card per fan-out of this chat (the agent ran the same job on several servers): a lane per
	// server with its status, an attempt badge when it was moved to another server, and Stop.
	// Each lane reuses SubAgentCard, with Open -> agent panel when its parent task is in this chat.
	// It stays empty (renders nothing) for chats without plans.
	import { onDestroy, untrack } from 'svelte';
	import { api } from '$lib/api';
	import type { FleetLane, FleetPlan } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { fleet } from '$lib/state/fleet.svelte';
	import { live as live_, type SubagentRow } from '$lib/state/live.svelte';
	import { agentsPanel } from '$lib/state/agents.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ms } from '$lib/util/time';
	import Badge from './Badge.svelte';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';
	import PlanCard, { type PlanStep } from './cards/PlanCard.svelte';
	import SubAgentCard from './SubAgentCard.svelte';
	import VirtualList from './VirtualList.svelte';

	interface Props {
		threadId: string;
		/** poll interval while something is running (ms) */
		every?: number;
	}
	let { threadId, every = 2500 }: Props = $props();

	let plans = $state<FleetPlan[]>([]);
	let timer: ReturnType<typeof setTimeout> | undefined;
	let alive = true;
	let seq = 0;

	const FINAL = ['done', 'failed', 'stopped'];
	const live = (l: FleetLane) => !FINAL.includes(l.status);
	/** an hour after a fan-out finished it is history: the chat no longer shows its card */
	const STALE_AFTER_S = 3600;
	// A finished plan (including one whose lanes never started: their server was offline) stays for
	// an hour after the run that started it ended, so its results and "Could not start" errors are
	// seen; then it is dropped so old failures do not sit at the end of the chat. Without a known
	// parent run, the plan's own age counts (and only once nothing in it is live).
	function endedAt(p: FleetPlan): number {
		const parent = p.parent_task_id ? live_.tasks[p.parent_task_id] : undefined;
		if (parent) {
			if (!FINAL.includes(parent.status)) return 0;
			return ms(parent.finished_at ?? null) / 1000;
		}
		return p.created_at > 1e9 ? p.created_at : 0;
	}
	function shown(p: FleetPlan): boolean {
		if (p.lanes.some(live)) return true;
		const at = endedAt(p);
		return !(at > 0 && Date.now() / 1000 - at > STALE_AFTER_S);
	}
	const visiblePlans = $derived(plans.filter(shown));

	async function load() {
		const mine = ++seq;
		const id = threadId;
		try {
			const got = await api.fleetPlans(id);
			if (!alive || mine !== seq || id !== threadId) return;
			plans = got;
			fleet.note(got.flatMap((p) => p.lanes));
		} catch {
			// not available on this hub, or a blip: try again next round
		}
		if (!alive) return;
		const busy = plans.some((p) => p.lanes.some(live));
		timer = setTimeout(load, busy ? every : every * 4);
	}

	$effect(() => {
		void threadId;
		untrack(() => {
			plans = [];
			clearTimeout(timer);
			void load();
		});
	});
	onDestroy(() => {
		alive = false;
		clearTimeout(timer);
	});

	const server = (l: FleetLane) => app.nodes.find((n) => n.id === l.node_id)?.name ?? (l.target.startsWith('tag:') ? '' : l.target);
	function sub(l: FleetLane): SubagentRow {
		const state = l.status === 'failed' ? 'failed' : l.status === 'done' || l.status === 'stopped' ? 'done' : 'running';
		return {
			id: l.task_id || l.label,
			goal: l.label,
			state,
			text: l.waiting || (l.status === 'failed' ? (l.error ?? '') : (l.summary ?? ''))
		};
	}
	// a lane's task is a delegated child task: it shows as a kind:'task' row in its parent's
	// agent panel, so the card can open it there (only when the parent task is known here)
	function openLane(l: FleetLane): (() => void) | undefined {
		const parent = l.task_id ? live_.tasks[l.task_id]?.parent_task_id : undefined;
		if (!parent || !live_.tasks[parent]) return undefined;
		return () => agentsPanel.show(parent, l.task_id);
	}
	// the same lanes as an in-chat plan: one numbered step per lane
	function planSteps(p: FleetPlan): PlanStep[] {
		return p.lanes.map((l) => ({
			id: l.label,
			title: l.label,
			why: l.waiting || (l.status === 'failed' ? l.error : l.status === 'stopped' ? 'Stopped' : l.summary?.split(/\r?\n/)[0]?.slice(0, 140)) || undefined,
			state: l.status === 'done' ? 'done' : l.status === 'running' || l.status === 'queued' ? 'running' : l.status === 'waiting' || l.waiting || l.status === 'failed' ? 'blocked' : 'pending',
			priority: l.attempt > 1 ? `attempt ${l.attempt}` : server(l) || undefined
		}));
	}
	function statusText(l: FleetLane) {
		if (l.waiting) return 'Waiting';
		return { pending: 'Queued', queued: 'Starting', running: 'Working', waiting: 'Needs approval', done: 'Done', failed: 'Failed', stopped: 'Stopped' }[l.status] ?? l.status;
	}

	async function stop(p: FleetPlan, l: FleetLane) {
		try {
			await api.stopFleetLane(p.id, l.label);
			await load();
		} catch (e) {
			toast.err(e);
		}
	}
	async function stopAll(p: FleetPlan) {
		try {
			await api.stopFleetPlan(p.id);
			await load();
		} catch (e) {
			toast.err(e);
		}
	}

	// many lanes: grouped by server past GROUP_AT, virtualized (compact rows) past VIRTUAL_AT
	const GROUP_AT = 20;
	const VIRTUAL_AT = 40;
	const ROW_H = 40;
	type LaneRow = { type: 'head'; key: string; label: string; count: number } | { type: 'lane'; key: string; lane: FleetLane };
	const grouped = (p: FleetPlan) => p.lanes.length > GROUP_AT;
	function laneRows(p: FleetPlan): LaneRow[] {
		if (!grouped(p)) return p.lanes.map((l) => ({ type: 'lane', key: `l:${l.label}`, lane: l }));
		const by = new Map<string, FleetLane[]>();
		for (const l of p.lanes) {
			const k = server(l) || 'Any server';
			(by.get(k) ?? by.set(k, []).get(k)!).push(l);
		}
		const out: LaneRow[] = [];
		for (const [k, lanes] of by) {
			out.push({ type: 'head', key: `h:${k}`, label: k, count: lanes.length });
			for (const l of lanes) out.push({ type: 'lane', key: `l:${l.label}`, lane: l });
		}
		return out;
	}
</script>

{#snippet laneSide(p: FleetPlan, l: FleetLane, showServer: boolean)}
	<span class="flex flex-wrap items-center justify-end gap-1.5">
		{#if showServer && server(l)}<Badge>{server(l)}</Badge>{/if}
		{#if l.attempt > 1}<span data-testid="lane-attempt"><Badge tone="warn">Attempt {l.attempt}</Badge></span>{/if}
		<span class="text-xs text-subtle" data-testid="lane-status">{statusText(l)}</span>
	</span>
	{#if live(l)}
		<Button variant="ghost" size="sm" label="Stop {l.label}" onclick={() => stop(p, l)}>Stop</Button>
	{/if}
{/snippet}

{#each visiblePlans as p (p.id)}
	{@const active = p.lanes.filter(live).length}
	{@const rows = laneRows(p)}
	<section class="rise space-y-2" aria-label="Work on {p.lanes.length} servers" data-testid="plan-lanes" data-plan={p.id}>
		{#if p.lanes.length > 1 && p.lanes.length <= GROUP_AT}
			<PlanCard title={p.lanes.length === 1 ? 'Plan' : `Plan: ${p.lanes.length} servers`} steps={planSteps(p)} collapsed={p.lanes.every((l) => !live(l))} />
		{/if}
		<div class="flex items-center justify-between gap-3">
			<span class="eyebrow">
				{p.lanes.length === 1 ? 'Running on a server' : `Running on ${p.lanes.length} servers`}
				{#if active > 0}<span class="text-subtle"> · {active} still going</span>{/if}
			</span>
			{#if active > 1}<Button variant="ghost" size="sm" onclick={() => stopAll(p)}>Stop all</Button>{/if}
		</div>
		{#if rows.length > VIRTUAL_AT}
			<!-- many lanes: compact fixed-height rows, only the visible ones in the DOM -->
			<div class="rounded-lg border border-border" style="height:min(60vh, {rows.length * ROW_H}px)" data-testid="lanes-virtual">
				<VirtualList items={rows} itemHeight={ROW_H} overscan={8} key={(r) => r.key} label="Lanes">
					{#snippet children(r: LaneRow)}
						{#if r.type === 'head'}
							<div class="flex items-end px-3 pb-1" style="height:{ROW_H}px"><span class="eyebrow">{r.label} <span class="tabular-nums text-subtle">{r.count}</span></span></div>
						{:else}
							{@const l = r.lane}
							{@const open = openLane(l)}
							<div class="flex items-center gap-2 border-t border-border px-3" style="height:{ROW_H}px" data-testid="lane" data-lane={l.label} data-status={l.status} data-attempt={l.attempt}>
								<Dot state={l.status === 'failed' ? 'error' : live(l) ? (l.status === 'waiting' || l.waiting ? 'waiting' : 'running') : 'done'} />
								{#if open}
									<button type="button" class="pressable min-w-0 flex-1 truncate text-left text-sm hover:underline" title="Open in the agents panel" onclick={open}>{l.label}</button>
								{:else}
									<span class="min-w-0 flex-1 truncate text-sm" title={sub(l).text || l.label}>{l.label}</span>
								{/if}
								<div class="flex shrink-0 items-center gap-1.5">{@render laneSide(p, l, !grouped(p))}</div>
							</div>
						{/if}
					{/snippet}
				</VirtualList>
			</div>
		{:else}
			{#each rows as r (r.key)}
				{#if r.type === 'head'}
					<div class="eyebrow pt-1">{r.label} <span class="tabular-nums text-subtle">{r.count}</span></div>
				{:else}
					{@const l = r.lane}
					<div class="flex items-start gap-2" data-testid="lane" data-lane={l.label} data-status={l.status} data-attempt={l.attempt}>
						<div class="min-w-0 flex-1"><SubAgentCard sub={sub(l)} onopen={openLane(l)} /></div>
						<div class="flex shrink-0 flex-col items-end gap-1 pt-2.5">{@render laneSide(p, l, !grouped(p))}</div>
					</div>
				{/if}
			{/each}
		{/if}
	</section>
{/each}
