<script lang="ts">
	// One card per fan-out of this chat (the agent ran the same job on several servers): a lane per
	// server with its status, an attempt badge when it was moved to another server, and Stop.
	// Each lane reuses SubAgentCard. It stays empty (renders nothing) for chats without plans.
	import { onDestroy, untrack } from 'svelte';
	import { api } from '$lib/api';
	import type { FleetLane, FleetPlan } from '$lib/api/types';
	import type { SubagentRow } from '$lib/state/live.svelte';
	import { app } from '$lib/state/app.svelte';
	import { fleet } from '$lib/state/fleet.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from './Badge.svelte';
	import Button from './Button.svelte';
	import SubAgentCard from './SubAgentCard.svelte';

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
</script>

{#each plans as p (p.id)}
	{@const active = p.lanes.filter(live).length}
	<section class="rise space-y-2" aria-label="Work on {p.lanes.length} servers" data-testid="plan-lanes" data-plan={p.id}>
		<div class="flex items-center justify-between gap-3">
			<span class="eyebrow">
				{p.lanes.length === 1 ? 'Running on a server' : `Running on ${p.lanes.length} servers`}
				{#if active > 0}<span class="text-subtle"> · {active} still going</span>{/if}
			</span>
			{#if active > 1}<Button variant="ghost" size="sm" onclick={() => stopAll(p)}>Stop all</Button>{/if}
		</div>
		{#each p.lanes as l (l.label)}
			<div class="flex items-start gap-2" data-testid="lane" data-lane={l.label} data-status={l.status} data-attempt={l.attempt}>
				<div class="min-w-0 flex-1"><SubAgentCard sub={sub(l)} /></div>
				<div class="flex shrink-0 flex-col items-end gap-1 pt-2.5">
					<span class="flex flex-wrap items-center justify-end gap-1.5">
						{#if server(l)}<Badge>{server(l)}</Badge>{/if}
						{#if l.attempt > 1}<span data-testid="lane-attempt"><Badge tone="warn">Attempt {l.attempt}</Badge></span>{/if}
						<span class="text-xs text-subtle" data-testid="lane-status">{statusText(l)}</span>
					</span>
					{#if live(l)}
						<Button variant="ghost" size="sm" label="Stop {l.label}" onclick={() => stop(p, l)}>Stop</Button>
					{/if}
				</div>
			</div>
		{/each}
	</section>
{/each}
