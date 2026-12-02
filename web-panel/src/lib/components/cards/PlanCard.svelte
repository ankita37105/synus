<script module lang="ts">
	export type PlanStepState = 'pending' | 'running' | 'done' | 'blocked';
	export interface PlanStep {
		id: string;
		title: string;
		/** one grey line under the title */
		why?: string;
		state: PlanStepState;
		/** right-aligned grey word: critical / high / medium ... */
		priority?: string;
	}
	export const STEP_LABEL: Record<PlanStepState, string> = {
		pending: 'Not started',
		running: 'Working',
		done: 'Done',
		blocked: 'Needs you'
	};
	/** "2 of 5 done", plus ", 1 needs you" when something is stuck */
	export function planSummary(steps: Pick<PlanStep, 'state'>[]): string {
		const done = steps.filter((s) => s.state === 'done').length;
		const blocked = steps.filter((s) => s.state === 'blocked').length;
		return `${done} of ${steps.length} done${blocked ? `, ${blocked} need${blocked === 1 ? 's' : ''} you` : ''}`;
	}
</script>

<script lang="ts">
	// In-chat plan: numbered steps joined by a thin connector line. Each step is pending, running
	// (spinner), done (check) or blocked. Collapsible to its title and a one-line summary.
	import Icon from '../Icon.svelte';
	import Spinner from '../Spinner.svelte';

	interface Props {
		title?: string;
		steps: PlanStep[];
		/** start folded */
		collapsed?: boolean;
		class?: string;
	}
	let { title = 'Plan', steps, collapsed = false, class: cls = '' }: Props = $props();

	// svelte-ignore state_referenced_locally
	let open = $state(!collapsed);
	const uid = $props.id();
	const summary = $derived(planSummary(steps));
</script>

{#if steps.length}
	<section
		class="rise rounded-[20px] bg-bubble-bot px-4 py-3 text-fg {cls}"
		aria-labelledby="{uid}-title"
		data-testid="plan-card"
	>
		<h3 id="{uid}-title" class="text-label text-fg">
			<button
				type="button"
				class="pressable flex w-full min-w-0 items-center gap-2 rounded-ctl text-left"
				aria-expanded={open}
				aria-controls="{uid}-steps"
				data-testid="plan-toggle"
				onclick={() => (open = !open)}
			>
				<span class="min-w-0 flex-1 truncate">{title}</span>
				<span class="shrink-0 text-meta text-subtle tabular-nums" data-testid="plan-summary">{summary}</span>
				<Icon name="chevron-down" size={14} class="shrink-0 text-subtle transition-transform {open ? 'rotate-180' : ''}" />
			</button>
		</h3>

		{#if open}
			<ol id="{uid}-steps" role="list" class="mt-3 flex flex-col" data-testid="plan-steps">
				{#each steps as s, i (s.id)}
					{@const last = i === steps.length - 1}
					<li class="relative flex min-w-0 gap-3 {last ? '' : 'pb-3'}" data-testid="plan-step" data-state={s.state} data-step={s.id}>
						{#if !last}
							<span class="absolute bottom-0 left-[10.5px] top-6 w-px bg-border" aria-hidden="true" data-testid="plan-connector"></span>
						{/if}
						<span
							class="relative grid h-[22px] w-[22px] shrink-0 place-items-center rounded-full border text-micro font-medium tabular-nums {s.state ===
							'done'
								? 'border-transparent bg-done-soft text-done'
								: s.state === 'blocked'
									? 'border-transparent bg-waiting-soft text-waiting'
									: s.state === 'running'
										? 'border-transparent bg-running-soft text-running'
										: 'border-border-strong bg-bubble-bot text-muted'}"
							aria-hidden="true"
						>
							{#if s.state === 'done'}
								<Icon name="check" size={12} class="stroke-[2.5]" />
							{:else if s.state === 'running'}
								<Spinner size={12} />
							{:else if s.state === 'blocked'}
								<Icon name="alert" size={12} />
							{:else}
								{i + 1}
							{/if}
						</span>
						<div class="min-w-0 flex-1">
							<div class="flex min-w-0 items-baseline gap-2">
								<span class="min-w-0 flex-1 break-words text-sm font-medium {s.state === 'done' ? 'text-fg-2' : 'text-fg'}">{s.title}</span>
								{#if s.priority}<span class="shrink-0 text-meta text-subtle" data-testid="plan-priority">{s.priority}</span>{/if}
							</div>
							{#if s.why}<p class="mt-0.5 text-meta text-muted">{s.why}</p>{/if}
							<span class="sr-only">{STEP_LABEL[s.state]}</span>
						</div>
					</li>
				{/each}
			</ol>
		{/if}
	</section>
{/if}
