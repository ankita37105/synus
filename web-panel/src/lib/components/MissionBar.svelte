<script module lang="ts">
	import type { Mission } from '$lib/api/types';

	/** "next run soon", "next run at 14:05", "next run tomorrow at 09:00"; '' when nothing is scheduled.
	 * No seconds and no countdown, so it never needs a ticking clock. */
	export function wakeText(m: Pick<Mission, 'state' | 'next_wake_at'>, now: number): string {
		if (m.state !== 'active' || !m.next_wake_at) return '';
		if (m.next_wake_at - now <= 60_000) return 'next run soon';
		const at = new Date(m.next_wake_at);
		const clock = at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
		const today = new Date(now);
		if (at.toDateString() === today.toDateString()) return `next run at ${clock}`;
		const tomorrow = new Date(today.getFullYear(), today.getMonth(), today.getDate() + 1);
		if (at.toDateString() === tomorrow.toDateString()) return `next run tomorrow at ${clock}`;
		return `next run ${at.toLocaleDateString([], { month: 'short', day: 'numeric' })} at ${clock}`;
	}

	export const MISSION_LABEL: Record<Mission['state'], string> = {
		active: 'Working',
		paused: 'Paused',
		blocked: 'Needs you',
		done: 'Finished'
	};
</script>

<script lang="ts">
	// A chat's mission (an agent that keeps working on a goal in cycles): goal, state, cycle,
	// the next wake, Pause / Resume / Stop and, when blocked, what it needs (with a Connect link).
	import { missions } from '$lib/state/missions.svelte';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';
	import { needConnector } from '$lib/util/needs';
	import TeamNotes from './memory/TeamNotes.svelte';
	import PlanCard, { planSummary, type PlanStep } from './cards/PlanCard.svelte';

	interface Props {
		threadId: string;
		/** a cycle of this mission is running right now */
		running?: boolean;
		/** answer a need that is not a connector: focus the chat composer */
		onreply?: () => void;
	}
	let { threadId, running = false, onreply }: Props = $props();

	const m = $derived(missions.get(threadId));
	const busy = $derived(!!missions.busy[threadId]);


	const dot = $derived(
		!m ? 'idle' : m.state === 'blocked' ? 'waiting' : m.state === 'active' ? 'running' : m.state === 'done' ? 'done' : 'idle'
	);
	const meta = $derived.by(() => {
		if (!m) return '';
		const parts: string[] = [];
		if (m.cycle > 0) parts.push(`cycle ${m.cycle}`);
		if (m.state === 'active') parts.push(running ? 'working now' : wakeText(m, Date.now()));
		if (m.state === 'active' && m.daily_cap > 0 && m.cycles_today >= m.daily_cap) parts.push('daily limit reached, back tomorrow');
		return parts.filter(Boolean).join(' · ');
	});
	let open = $state(false);
	// the plan is one small chip in the bar; its steps open below on demand
	let planOpen = $state(false);
	/** the mission plan as PlanCard steps (the note is the grey "why" line) */
	const planSteps = $derived<PlanStep[]>((m?.plan ?? []).map((s, i) => ({ id: `p${i}`, title: s.title, state: s.state, why: s.note })));

	const btn =
		'pressable inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-50';
</script>

{#if m}
	<div class="shrink-0 border-b border-border px-5 md:px-6" data-testid="mission-bar" data-state={m.state}>
		<div class="mx-auto flex w-full max-w-col flex-wrap items-center gap-x-3 gap-y-1 py-2">
			<span class="inline-flex shrink-0 items-center gap-2 text-sm">
				<Dot state={dot} size={7} pulse={m.state === 'active'} />
				<span class="text-fg" role="status">{MISSION_LABEL[m.state]}</span>
			</span>
			<button
				type="button"
				class="min-w-0 flex-1 basis-full truncate text-left text-sm text-muted enabled:hover:text-fg md:basis-auto"
				title={m.goal}
				disabled={!m.last_report}
				aria-expanded={m.last_report ? open : undefined}
				onclick={() => (open = !open)}
				data-testid="mission-goal"
			>
				{m.goal || 'Keep working'}
			</button>
			{#if meta}<span class="shrink-0 text-xs text-subtle tabular-nums" data-testid="mission-meta">{meta}</span>{/if}
			{#if planSteps.length}
				<button
					type="button"
					class="pressable inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg coarse:min-h-11"
					aria-expanded={planOpen}
					onclick={() => (planOpen = !planOpen)}
					data-testid="mission-plan-chip"
				>
					Plan · {planSummary(planSteps)}<Icon name="chevron-right" size={11} class="transition-transform {planOpen ? 'rotate-90' : ''}" />
				</button>
			{/if}
			<span class="inline-flex shrink-0 items-center gap-0.5">
				{#if m.state === 'active'}
					<button type="button" class={btn} disabled={busy} onclick={() => missions.pause(threadId)} data-testid="mission-pause">Pause</button>
				{:else}
					<button type="button" class={btn} disabled={busy} onclick={() => missions.resume(threadId)} data-testid="mission-resume">
						{m.state === 'done' ? 'Start again' : 'Resume'}
					</button>
				{/if}
				{#if m.state !== 'done'}
					<button type="button" class={btn} disabled={busy} onclick={() => missions.finish(threadId)} data-testid="mission-stop">Stop</button>
				{/if}
			</span>
		</div>
		{#if m.state === 'blocked' && m.needs.length}
			<ul class="mx-auto w-full max-w-col space-y-1 pb-2" data-testid="mission-needs">
				{#each m.needs as need, i (i)}
					<li class="flex items-center gap-2 rounded-lg bg-waiting-soft px-3 py-1.5 text-sm">
						<Icon name="alert" size={13} />
						<span class="min-w-0 flex-1 truncate text-fg" title={need}>{need}</span>
						{#if needConnector(need)}
							<a href="/connectors" class="pressable shrink-0 rounded-md px-2 py-0.5 text-accent hover:bg-hover">Connect</a>
						{:else if onreply}
							<button type="button" class="pressable shrink-0 rounded-md px-2 py-0.5 text-accent hover:bg-hover" onclick={onreply}>Reply</button>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
		{#if planSteps.length && planOpen}
			<div class="mx-auto w-full max-w-col pb-2" data-testid="mission-plan">
				<PlanCard title="Plan" steps={planSteps} />
			</div>
		{/if}
		<TeamNotes board={threadId} />
		{#if open && m.last_report}
			<p class="mx-auto w-full max-w-col whitespace-pre-line pb-2 text-sm text-muted" data-testid="mission-report">
				<span class="text-subtle">Last report:</span> {m.last_report.length > 600 ? `${m.last_report.slice(0, 599)}…` : m.last_report}
			</p>
		{/if}
	</div>
{/if}
