<script lang="ts">
	// Per-agent controls: Message, Pause/Resume, Stop (confirmed), Retry (opens the retry modal).
	// Every control reads agent.can. A control that is not allowed stays visible and focusable
	// (aria-disabled, not disabled) with a title saying why, so keyboard and pointer users both learn it.
	import { tick } from 'svelte';
	import type { AgentAction, SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { live } from '$lib/state/live.svelte';
	import Button from '../Button.svelte';
	import Modal from '../Modal.svelte';
	import Icon, { type IconName } from '../Icon.svelte';
	import Spinner from '../Spinner.svelte';
	import SpawnAgentModal from './SpawnAgentModal.svelte';
	import { disabledReason, isFinal, isTaskOpen, sweepModal } from './meta';

	interface Props {
		taskId: string;
		agent: SubAgent;
		compact?: boolean;
	}
	let { taskId, agent, compact = false }: Props = $props();

	const uid = `ac${Math.random().toString(36).slice(2, 9)}`;
	let confirmStop = $state(false);
	let retryOpen = $state(false);
	let stopping = $state(false);
	// a card remounts when its agent changes status group: never leave its open dialog behind
	$effect(() => () => sweepModal(uid));

	const ctx = $derived({ supported: agents.supported[taskId] !== false, taskOpen: isTaskOpen(live.tasks[taskId]) });
	const busy = $derived(agents.busy[`${taskId}/${agent.id}`] ?? '');
	const paused = $derived(agent.status === 'paused');

	interface Ctl {
		action: AgentAction;
		label: string;
		icon: IconName | 'pause' | 'play';
		danger?: boolean;
		run: () => void;
	}

	const controls = $derived.by<Ctl[]>(() => {
		const list: Ctl[] = [];
		if (agent.kind !== 'task') {
			list.push({ action: 'message', label: 'Message', icon: 'chat', run: openMessage });
			list.push(
				paused
					? { action: 'resume', label: 'Resume', icon: 'play', run: () => void agents.resume(taskId, agent.id) }
					: { action: 'pause', label: 'Pause', icon: 'pause', run: () => void agents.pause(taskId, agent.id) }
			);
		}
		list.push({ action: 'stop', label: 'Stop', icon: 'stop', danger: true, run: () => (confirmStop = true) });
		if (agent.kind !== 'task') list.push({ action: 'retry', label: 'Retry', icon: 'retry', run: () => (retryOpen = true) });
		// compact (cards): only the controls that fit the agent's phase; live agents never show Retry,
		// finished ones show only Retry. The full view keeps every control visible with its reason.
		if (compact) return list.filter((c) => (isFinal(agent.status) ? c.action === 'retry' : c.action !== 'retry'));
		return list;
	});

	async function openMessage() {
		agentsPanel.show(taskId, agent.id);
		await tick();
		// the detail view may mount a frame later (panel opening)
		for (let i = 0; i < 3; i++) {
			const box = document.querySelector<HTMLTextAreaElement>(`[data-agent-message="${agent.id}"]`);
			if (box) {
				box.focus();
				return;
			}
			await new Promise((r) => requestAnimationFrame(() => r(null)));
		}
	}

	function press(c: Ctl, e: MouseEvent) {
		e.stopPropagation();
		if (disabledReason(agent, c.action, ctx) || busy) return;
		c.run();
	}
</script>

<div class="flex items-center gap-1.5 {compact ? 'flex-nowrap' : 'flex-wrap'}" role="group" aria-label="Controls for {agent.name}" data-testid="agent-controls">
	{#each controls as c (c.action)}
		{@const why = disabledReason(agent, c.action, ctx)}
		{@const spinning = busy === c.action}
		<button
			type="button"
			class="pressable inline-flex select-none items-center justify-center gap-1.5 whitespace-nowrap rounded-md border font-medium {compact
				? 'h-7 w-7 rounded-full'
				: 'h-8 px-3 text-sm'} {why
				? 'cursor-not-allowed border-border text-subtle opacity-50'
				: c.danger
					? 'border-border-strong text-danger hover:bg-hover'
					: 'border-border-strong text-fg hover:bg-hover'}"
			aria-disabled={why || busy ? 'true' : undefined}
			aria-label={compact ? `${c.label} ${agent.name}` : undefined}
			aria-describedby={why ? `${uid}-${c.action}` : undefined}
			title={why ?? (compact ? c.label : undefined)}
			data-action={c.action}
			data-allowed={why ? 'false' : 'true'}
			onclick={(e) => press(c, e)}
		>
			{#if spinning}<Spinner size={compact ? 12 : 13} />{:else if c.icon === 'pause' || c.icon === 'play'}<svg width={compact ? 13 : 14} height={compact ? 13 : 14} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">{#if c.icon === 'pause'}<rect x="6" y="5" width="4" height="14" rx="1.2" /><rect x="14" y="5" width="4" height="14" rx="1.2" />{:else}<path d="M8 5.5v13a1 1 0 0 0 1.5.86l10.5-6.5a1 1 0 0 0 0-1.72L9.5 4.64A1 1 0 0 0 8 5.5z" />{/if}</svg>{:else}<Icon name={c.icon as IconName} size={compact ? 13 : 14} />{/if}
			{#if !compact}{c.label}{/if}
		</button>
		{#if why}<span id="{uid}-{c.action}" class="sr-only">{why}</span>{/if}
	{/each}
</div>

<Modal open={confirmStop} title="Stop {agent.name}?" width="max-w-md" onclose={() => (confirmStop = false)}>
	<span data-modal-owner={uid} hidden></span>
	<p class="text-base text-muted">
		{agent.kind === 'task'
			? 'The delegated task stops on its server. What it finished so far stays.'
			: 'The agent stops now, even in the middle of a step. The main agent keeps working. You can retry this agent while the task is still running.'}
	</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (confirmStop = false)}>Cancel</Button>
		<Button
			variant="danger"
			loading={stopping}
			onclick={async () => {
				stopping = true;
				try {
					await agents.stop(taskId, agent.id);
				} finally {
					stopping = false;
					confirmStop = false;
				}
			}}>Stop agent</Button
		>
	{/snippet}
</Modal>

{#if retryOpen}
	<SpawnAgentModal {taskId} retryOf={agent} open={retryOpen} onclose={() => (retryOpen = false)} />
{/if}
