<script module lang="ts">
	// tasks whose agents were fetched once (GET /api/tasks/{id}/agents), across TaskBlock instances
	const loadedAgents = new Set<string>();
	/** compact agent cards shown inline before "Show all N" */
	export const INLINE_AGENTS = 4;
</script>

<script lang="ts">
	// Everything the agent does for one task: "Thinking…" shimmer that collapses
	// to "Thought for Ns", a collapsible one-line-per-step timeline, subagent
	// cards (compact agent-panel cards, or the legacy subagent_delta cards when the panel
	// state has nothing) and approval requests.
	import { live } from '$lib/state/live.svelte';
	import { app } from '$lib/state/app.svelte';
	import { duration, ms } from '$lib/util/time';
	import { stepView } from '$lib/util/steps';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import SubAgentCard from './SubAgentCard.svelte';
	import AgentsChip from './agents/AgentsChip.svelte';
	import AgentFace from './agents/AgentFace.svelte';
	import { plainStatus } from './agents/meta';
	import TaskBlock from './TaskBlock.svelte';
	import ApprovalCard from './ApprovalCard.svelte';
	import Icon from './Icon.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		taskId: string;
		/** rendered inside a parent task (delegated child task) */
		nested?: boolean;
	}
	let { taskId, nested = false }: Props = $props();

	const task = $derived(live.tasks[taskId]);
	const serverName = $derived(
		task?.node_id === 'cloud' ? 'Synus cloud' : (app.nodes.find((n) => n.id === task?.node_id)?.name ?? '')
	);
	// tasks delegated by this one (possibly to another server), oldest first
	const childTasks = $derived(
		Object.values(live.tasks)
			.filter((t) => t.parent_task_id === taskId)
			.sort((a, b) => Number(a.started_at) - Number(b.started_at))
	);
	const steps = $derived(live.steps[taskId] ?? []);
	const subs = $derived(live.subagents[taskId] ?? []);
	// agent-panel rows (hermes subagents + delegated child tasks); child tasks keep rendering as
	// nested TaskBlocks below, so the inline cards are the hermes ones only
	const allAgents = $derived(agents.list(taskId));
	const hermesAgents = $derived(allAgents.filter((a) => a.kind === 'hermes'));
	const inlineAgents = $derived(hermesAgents.slice(0, INLINE_AGENTS));
	const legacySubs = $derived(hermesAgents.length ? [] : subs);
	// fetch the server's view once, the first time this task shows subagents
	$effect(() => {
		if (!hermesAgents.length || loadedAgents.has(taskId)) return;
		loadedAgents.add(taskId);
		void agents.load(taskId);
	});
	const approvals = $derived(live.approvals[taskId] ?? []);
	const active = $derived(task?.status === 'running' || task?.status === 'queued');
	// "Auto · claude-opus-5-5" when the hub chose the model (older hubs send no flag: nothing shows)
	const autoModel = $derived(task?.auto && task.model && task.model !== 'auto' ? task.model : '');
	const waiting = $derived(task?.status === 'waiting');

	let userOpen = $state<boolean | null>(null);
	const open = $derived(userOpen ?? (active || waiting));
	let openSteps = $state<Record<string, boolean>>({});

	let now = $state(Date.now());
	$effect(() => {
		if (!active) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});

	const elapsed = $derived.by(() => {
		if (!task) return 0;
		const start = ms(task.started_at);
		const end = task.finished_at ? ms(task.finished_at) : now;
		return Math.max(0, end - start);
	});
	const current = $derived([...steps].reverse().find((s) => s.state === 'running'));
	const headline = $derived(
		task?.status === 'done'
			? `Thought for ${duration(elapsed)}`
			: task?.status === 'stopped'
				? `Stopped after ${duration(elapsed)}`
				: task?.status === 'failed'
					? 'Task failed'
					: waiting
						? 'Waiting for you'
						: (current?.title ?? 'Thinking…')
	);
	const hasBody = $derived(steps.length > 0);
</script>

{#if task}
	<div class="rise space-y-3" data-testid={nested ? 'child-task' : 'task'}>
		{#if nested}
			<p class="flex items-center gap-1.5 text-xs text-subtle"><Icon name="layers" size={12} /> Delegated: <span class="truncate text-muted">{task.title}</span></p>
		{/if}
		<div>
			<div class="flex min-w-0 flex-wrap items-center gap-x-1 gap-y-1">
			<button
				type="button"
				class="pressable -ml-1 inline-flex min-w-0 max-w-full items-center gap-2 rounded-full py-1 pl-1 pr-3 text-label text-muted hover:text-fg"
				aria-expanded={open}
				disabled={!hasBody}
				onclick={() => (userOpen = !open)}
			>
				{#if waiting}
					<Dot state="waiting" />
				{:else if task.status === 'failed'}
					<Dot state="error" />
				{:else if !active}
					<Icon name="check" size={14} class="text-done" />
				{:else}
					<Dot state="running" />
				{/if}
				<span class="truncate font-normal {active ? 'shimmer' : ''}">{headline}</span>
				{#if active}<span class="text-xs text-subtle tabular-nums">{duration(elapsed)}</span>{/if}
				{#if serverName}
					<span class="inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 py-px text-xs font-normal text-subtle" data-testid="task-server" title="Server that ran this task"><Icon name="server" size={11} /> {serverName}</span>
				{/if}
				{#if autoModel}
					<span class="inline-flex min-w-0 shrink items-center gap-1 rounded-full border border-border px-2 py-px text-xs font-normal text-subtle" data-testid="task-model" title="Auto model picked {autoModel} for this task"><Icon name="bolt" size={11} /> <span class="truncate">Auto · {autoModel}</span></span>
				{/if}
				{#if hasBody}
					<Icon
						name="chevron-right"
						size={14}
						class="text-subtle transition-transform {open ? 'rotate-90' : ''}"
					/>
				{/if}
			</button>
			<AgentsChip {taskId} />
			</div>

			{#if open && hasBody}
				<ol class="relative mt-1 ml-[7px] space-y-0.5 border-l border-border pl-5">
					{#each steps as s (s.step_id)}
						{@const view = stepView(s)}
						<li class="rise" data-testid="step" data-tool={s.tool ?? ''}>
							<button
								type="button"
								class="pressable -ml-1 flex w-full items-center gap-2.5 rounded-md px-1 py-1 text-left hover:bg-surface"
								aria-expanded={!!openSteps[s.step_id]}
								disabled={!s.detail && !view?.url}
								onclick={() => (openSteps[s.step_id] = !openSteps[s.step_id])}
							>
								<span class="flex w-4 justify-center">
									{#if s.state === 'running'}<Dot state="running" size={7} />
									{:else if s.state === 'error'}<Icon name="x" size={14} class="text-danger" />
									{:else}<Icon name="check" size={14} class="text-subtle" />{/if}
								</span>
								{#if view}
									<Icon name={view.icon} size={13} class="shrink-0 text-subtle" />
									<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'text-fg' : 'text-muted'}">
										{view.label}{#if view.sub}<span class="text-subtle">:</span> <span class="text-fg/80" data-testid="step-sub">{view.sub}</span>{/if}
									</span>
								{:else}
									<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'text-fg' : 'text-muted'}">{s.title}</span>
								{/if}
								{#if s.tool}<span class="rounded-sm border border-border px-1.5 font-mono text-[11px] text-subtle" style="letter-spacing:0">{s.tool}</span>{/if}
								{#if s.state !== 'running' && s.elapsed_ms}<span class="text-xs tabular-nums text-subtle">{duration(s.elapsed_ms)}</span>{/if}
							</button>
							{#if openSteps[s.step_id] && view?.url}
								<a href={view.url} target="_blank" rel="noopener noreferrer" class="my-1 ml-6 inline-flex max-w-full items-center gap-1.5 truncate text-sm text-accent hover:underline"><Icon name="link" size={12} /> <span class="truncate">{view.url}</span></a>
							{/if}
							{#if openSteps[s.step_id] && s.detail}
								<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
							<pre tabindex="0" aria-label="Step details" class="my-1 ml-6 max-h-52 overflow-auto whitespace-pre-wrap rounded-md border border-border bg-surface px-3 py-2 font-mono text-[12.5px] leading-relaxed text-muted" style="letter-spacing:0">{s.detail}</pre>
							{/if}
						</li>
					{/each}
				</ol>
			{/if}
		</div>

		{#if inlineAgents.length}
			<!-- compact: one small face per helper; the full roster lives in the left sidebar -->
			<div class="flex flex-wrap items-center gap-1.5" data-testid="task-agents">
				{#each inlineAgents as a (a.id)}
					{@const on = agentsPanel.main && agentsPanel.selectedId === a.id}
					<button
						type="button"
						class="pressable inline-flex max-w-[15rem] items-center gap-2 rounded-full border py-1 pl-1 pr-3 text-left {on ? 'border-accent bg-surface' : a.status === 'waiting' ? 'border-[color:var(--st-waiting)] hover:bg-surface' : 'border-border hover:bg-surface'}"
						data-testid="agent-pill"
						data-agent-id={a.id}
						data-status={a.status}
						title={a.goal || a.name}
						onclick={() => agentsPanel.talk(taskId, a.id)}
					>
						<AgentFace id={a.id} name={a.name} status={a.status} size={22} />
						<span class="min-w-0">
							<span class="block truncate text-xs font-medium text-fg">{a.name}</span>
							<span class="block truncate text-[11px] leading-tight {a.status === 'waiting' ? 'text-waiting' : 'text-subtle'}">{plainStatus(a)}</span>
						</span>
					</button>
				{/each}
				{#if allAgents.length > inlineAgents.length}
					<button
						type="button"
						class="pressable inline-flex items-center gap-1 rounded-full px-2 py-1 text-sm text-muted hover:bg-hover hover:text-fg"
						data-testid="agents-show-all"
						onclick={() => agentsPanel.show(taskId)}
					>
						Show all {allAgents.length} agents <Icon name="chevron-right" size={13} />
					</button>
				{/if}
			</div>
		{:else if legacySubs.length}
			<div class="grid gap-2 sm:grid-cols-2">
				{#each legacySubs as sub (sub.id)}<SubAgentCard {sub} />{/each}
			</div>
		{/if}

		{#each approvals as a (a.approval_id)}
			<ApprovalCard {taskId} approval={a} />
		{/each}

		{#if task.status === 'failed' && task.error}
			<p class="text-sm text-danger">{task.error}</p>
		{/if}

		{#if childTasks.length}
			<div class="ml-[7px] space-y-4 border-l border-border pl-5">
				{#each childTasks as c (c.id)}<TaskBlock taskId={c.id} nested />{/each}
			</div>
		{/if}
	</div>
{/if}
