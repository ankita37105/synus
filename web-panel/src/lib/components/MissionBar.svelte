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

	const m = $derived(missions.shown(threadId));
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
	// the plan chip opens the steps on their own; the chevron opens everything
	let planOpen = $state(false);
	/** the mission plan as PlanCard steps (the note is the grey "why" line) */
	const planSteps = $derived<PlanStep[]>((m?.plan ?? []).map((s, i) => ({ id: `p${i}`, title: s.title, state: s.state, why: s.note })));
	const planDone = $derived(planSteps.filter((s) => s.state === 'done').length);
	/** open needs: amber when the mission is blocked on them, a quiet note while it keeps working */
	const needs = $derived(m && m.state !== 'done' ? (m.needs ?? []) : []);
	const blocked = $derived(m?.state === 'blocked');
	const firstNeed = $derived(needs[0] ?? '');

	const btn =
		'pressable inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-50';
	const action = 'pressable shrink-0 rounded-md px-2 py-0.5 text-sm text-accent hover:bg-hover coarse:min-h-11';
</script>

{#if m}
	<div class="relative shrink-0 border-b border-border px-5 md:px-6" data-testid="mission-bar" data-state={m.state}>
		<div class="mx-auto flex w-full max-w-col flex-wrap items-center gap-x-3 gap-y-1 py-2">
			<span class="inline-flex shrink-0 items-center gap-2 text-sm">
				<Dot state={dot} size={7} pulse={m.state === 'active'} />
				<span class="text-fg" role="status">{MISSION_LABEL[m.state]}</span>
			</span>
			{#if firstNeed}
				<span class="flex min-w-0 flex-1 basis-full items-center gap-2 md:basis-auto" data-testid="mission-needs">
					<span class="min-w-0 flex-1 truncate text-sm {blocked ? 'text-fg' : 'text-muted'}" title={firstNeed}>{blocked ? '' : 'Optional: '}{firstNeed}</span>
					{#if needConnector(firstNeed)}
						<a href="/connectors" class={action}>Connect</a>
					{:else if onreply}
						<button type="button" class={action} onclick={onreply}>Reply</button>
					{/if}
				</span>
			{:else}
				<span class="min-w-0 flex-1 basis-full truncate text-sm text-muted md:basis-auto" title={m.goal} data-testid="mission-summary">{m.goal || 'Keep working'}</span>
			{/if}
			{#if meta}<span class="shrink-0 text-xs text-subtle tabular-nums" data-testid="mission-meta">{meta}</span>{/if}
			{#if planSteps.length}
				<button
					type="button"
					class="pressable inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg coarse:min-h-11"
					title={planSummary(planSteps)}
					aria-label="Plan, {planSummary(planSteps)}"
					aria-expanded={planOpen || open}
					onclick={() => (planOpen = !planOpen)}
					data-testid="mission-plan-chip"
				>
					Plan {planDone}/{planSteps.length}
				</button>
			{/if}
			<TeamNotes board={threadId} compact />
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
				<button
					type="button"
					class="pressable inline-flex h-7 w-7 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg coarse:h-11 coarse:w-11"
					aria-label={open ? 'Hide mission details' : 'Show mission details'}
					aria-expanded={open}
					onclick={() => (open = !open)}
					data-testid="mission-expand"
				>
					<Icon name="chevron-down" size={14} class="transition-transform {open ? 'rotate-180' : ''}" />
				</button>
			</span>
		</div>
		{#if open}
			<div class="mx-auto w-full max-w-col space-y-2 pb-2 text-sm" data-testid="mission-details">
				<p class="whitespace-pre-line text-muted" data-testid="mission-goal">{m.goal || 'Keep working'}</p>
				{#if m.last_report}
					<p class="whitespace-pre-line text-muted" data-testid="mission-report">
						<span class="text-subtle">Last report:</span> {m.last_report.length > 600 ? `${m.last_report.slice(0, 599)}…` : m.last_report}
					</p>
				{/if}
				{#if needs.length > 1}
					<ul class="space-y-1" data-testid="mission-needs-more">
						{#each needs.slice(1) as need, i (i)}
							<li class="flex items-center gap-2 rounded-lg px-3 py-1.5 {blocked ? 'bg-waiting-soft' : 'bg-raised'}">
								<Icon name="alert" size={13} />
								<span class="min-w-0 flex-1 truncate text-fg" title={need}>{need}</span>
								{#if needConnector(need)}
									<a href="/connectors" class={action}>Connect</a>
								{:else if onreply}
									<button type="button" class={action} onclick={onreply}>Reply</button>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</div>
		{/if}
		{#if planSteps.length && (planOpen || open)}
			<div class="mx-auto w-full max-w-col pb-2" data-testid="mission-plan">
				<PlanCard title="Plan" steps={planSteps} />
			</div>
		{/if}
	</div>
{/if}
