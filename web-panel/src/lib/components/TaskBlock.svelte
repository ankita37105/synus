<script module lang="ts">
	// tasks whose agents were fetched once (GET /api/tasks/{id}/agents), across TaskBlock instances
	const loadedAgents = new Set<string>();
	/** compact agent cards shown inline before "Show all N" */
	export const INLINE_AGENTS = 4;
	/** helper faces on a finished run before "Show all N" */
	export const INLINE_FACES = 8;

	/** title prefix of a hub-started recovery turn (orch.RecoveryTitlePrefix) */
	export const RECOVERY_PREFIX = 'Continuing after a model error: ';

	/** "Mission · cycle 3" -> 3 (tasks the hub starts for a mission, docs/autonomy-contract.md 4.3) */
	export function missionCycle(title: string | undefined): number | null {
		const m = /^Mission\s*·\s*cycle\s+(\d+)/i.exec(title ?? '');
		return m ? Number(m[1]) : null;
	}

	/** live elapsed time at minute granularity: "" under a minute, "4 min", "1h 5m" */
	export function minutes(msTotal: number): string {
		const m = Math.floor(Math.max(0, msTotal) / 60_000);
		if (m < 1) return '';
		if (m < 60) return `${m} min`;
		return `${Math.floor(m / 60)}h ${m % 60}m`;
	}

	/** http(s) URLs in a report */
	export const URL_RE = /https?:\/\/[^\s)\]<>"']+/g;

	/** a mission cycle's report as one short plain paragraph (headings and markdown marks dropped) */
	export function reportText(md: string, max = 280): string {
		const t = md
			.split('\n')
			.filter((l) => l.trim() && !/^\s*(#{1,6}\s|```)/.test(l))
			.join(' ')
			.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
			.replace(/[*`>]+/g, '')
			.replace(/^\s*[-•]\s*/, '')
			.replace(/\s+/g, ' ')
			.trim();
		return t.length > max ? `${t.slice(0, max - 1)}…` : t;
	}

	/** what the run is doing right now, lower-case, e.g. "searching the web" */
	export function activity(view: { label: string; sub: string } | null, tool: string | undefined, title: string | undefined): string {
		if (tool === 'web_search') return 'searching the web';
		if (view) {
			const label = view.label.charAt(0).toLowerCase() + view.label.slice(1);
			return view.sub ? `${label} ${view.sub}` : label;
		}
		const t = (title ?? '').trim();
		return t ? t.charAt(0).toLowerCase() + t.slice(1) : '';
	}
</script>

<script lang="ts">
	// Everything the agent does for one task. Findings first: a running task shows one live line
	// ("Working · searching the web…") and its helpers; a finished one shows FindingsCard (headline,
	// key points, files, helpers) with the step list behind "Show work". prefs.detail "all" opens
	// the step list by default. Mission cycles ("Mission · cycle N") stay one line plus the report.
	import { live } from '$lib/state/live.svelte';
	import { app } from '$lib/state/app.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { duration, ms } from '$lib/util/time';
	import { stepView, summarizeSteps } from '$lib/util/steps';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import SubAgentCard from './SubAgentCard.svelte';
	import WorkCard from './cards/WorkCard.svelte';
	import type { WorkItem, WorkState } from '$lib/bots/types';
	import type { SubAgent } from '$lib/api/types';
	import AgentsChip from './agents/AgentsChip.svelte';
	import { watchHref } from './live/watch';
	import { plainStatus } from './agents/meta';
	import TaskBlock from './TaskBlock.svelte';
	import ApprovalCard from './ApprovalCard.svelte';
	import FindingsCard from './FindingsCard.svelte';
	import Icon from './Icon.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		taskId: string;
		/** rendered inside a parent task (delegated child task) */
		nested?: boolean;
		/** a failure the user already got past: the chat clears it (ChatView decides, chatFold.ts) */
		cleared?: boolean;
	}
	let { taskId, nested = false, cleared: clearedProp = false }: Props = $props();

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
	// nested TaskBlocks below, so the inline helpers are the hermes ones only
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
	const waiting = $derived(task?.status === 'waiting');
	const finished = $derived(task?.status === 'done' || task?.status === 'stopped' || task?.status === 'failed');
	// "Auto · claude-opus-5-5" when the hub chose the model (older hubs send no flag: nothing shows)
	const autoModel = $derived(task?.auto && task.model && task.model !== 'auto' ? task.model : '');
	const cycle = $derived(missionCycle(task?.title));
	const showAll = $derived(prefs.detail === 'all');

	let userOpen = $state<boolean | null>(null);
	const open = $derived(userOpen ?? showAll);
	let openSteps = $state<Record<string, boolean>>({});

	const elapsed = $derived.by(() => {
		if (!task) return 0;
		const start = ms(task.started_at);
		// no ticking clock: the time shows only once the task has finished
		if (!task.finished_at) return 0;
		const end = ms(task.finished_at);
		return Math.max(0, end - start);
	});
	const current = $derived([...steps].reverse().find((s) => s.state === 'running'));
	const busyHelpers = $derived(hermesAgents.filter((a) => a.status === 'running').length);
	const liveLine = $derived.by(() => {
		if (waiting) return 'Waiting for you';
		const what = current ? activity(stepView(current), current.tool, current.title) : '';
		if (what) return `Working · ${what}…`;
		if (busyHelpers) return `Working · ${busyHelpers === 1 ? '1 helper' : `${busyHelpers} helpers`} on it…`;
		return task?.status === 'queued' ? 'Starting…' : 'Thinking…';
	});
	// A failed Auto turn the hub resumed on another model (orch/autorecover.go) is not shown as
	// an error: a later top-level task of the thread carries the recovery title prefix.
	const recovered = $derived.by(() => {
		if (task?.status !== 'failed' || !task.thread_id || task.parent_task_id) return false;
		const end = ms(task.finished_at ?? task.started_at);
		return Object.values(live.tasks).some(
			(t) =>
				t.thread_id === task.thread_id &&
				t.id !== task.id &&
				!t.parent_task_id &&
				(t.title ?? '').startsWith(RECOVERY_PREFIX) &&
				ms(t.started_at) >= end - 1000
		);
	});
	const doneHeadline = $derived(
		task?.status === 'stopped'
			? `Stopped after ${duration(elapsed)}`
			: recovered
				? `Switched model after ${duration(elapsed)}`
				: task?.status === 'failed'
				? elapsed >= 1000
					? `Failed after ${duration(elapsed)}`
					: 'Task failed'
				: `Thought for ${duration(elapsed)}`
	);
	const tally = $derived(summarizeSteps(steps));
	// the model's reasoning for this task (streamed on its reply message; MessageBubble leaves it
	// to this block so there is one "Thinking…" row)
	const thinking = $derived.by(() => {
		const threadId = task?.thread_id;
		if (!threadId) return '';
		const parts: string[] = [];
		for (const m of live.messages[threadId] ?? []) {
			if (m.task_id === taskId && m.role === 'assistant' && live.thinking[m.id]) parts.push(live.thinking[m.id]!);
		}
		return parts.join('\n\n').trim();
	});
	const hasBody = $derived(steps.length > 0 || !!thinking);
	// the task's final answer: the last assistant message posted for it
	const answer = $derived.by(() => {
		const threadId = task?.thread_id;
		if (!threadId || !finished) return '';
		let best: { at: number; text: string } | null = null;
		for (const m of live.messages[threadId] ?? []) {
			if (m.task_id !== taskId || m.role !== 'assistant' || !m.content.trim()) continue;
			const at = ms(m.created_at);
			if (!best || at >= best.at) best = { at, text: m.content };
		}
		return best?.text ?? '';
	});
	const files = $derived(live.files[taskId] ?? []);
	const liveHref = $derived(watchHref(taskId));
	// a cycle report: plain text without the raw URLs (they get their own "N links" list)
	const reportLinks = $derived(cycle != null ? [...new Set(answer.match(URL_RE) ?? [])].map((u) => u.replace(/[).,;]+$/, '')) : []);
	const report = $derived(cycle != null ? reportText(answer.replace(URL_RE, '')).replace(/\s+([,.:;])/g, '$1').replace(/\(\s*\)/g, '') : '');
	let linksOpen = $state(false);
	/** a failure the user had an hour to see is cleared from the chat (chatFold.ts) */
	const cleared = $derived(!nested && clearedProp && task?.status === 'failed');

	/** a helper as a compact WorkCard row: name, plain status line, state pill */
	const HELPER_STATE: Record<string, WorkState> = { running: 'running', waiting: 'waiting', queued: 'queued', done: 'done', failed: 'failed', stopped: 'stopped', paused: 'stopped' };
	function helperItem(a: SubAgent): WorkItem {
		return {
			id: a.id,
			title: a.name,
			state: HELPER_STATE[a.status] ?? 'running',
			where: plainStatus(a),
			...(a.started_at ? { startedAt: new Date(a.started_at).toISOString() } : {})
		};
	}
</script>

{#snippet metaChips()}
	{#if serverName}
		<span class="inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 py-px text-xs font-normal text-subtle" data-testid="task-server" title="Server that ran this task"><Icon name="server" size={11} /> {serverName}</span>
	{/if}
	{#if autoModel}
		<span class="inline-flex min-w-0 shrink items-center gap-1 rounded-full border border-border px-2 py-px text-xs font-normal text-subtle" data-testid="task-model" title="Auto model picked {autoModel} for this task"><Icon name="bolt" size={11} /> <span class="truncate">Auto · {autoModel}</span></span>
	{/if}
	<AgentsChip {taskId} />
	{#if (active || waiting) && !nested && liveHref}
		<a href={liveHref} class="pressable inline-flex shrink-0 items-center gap-1 rounded-full border border-border px-2 py-px text-xs font-normal text-subtle hover:bg-hover hover:text-fg" data-testid="watch-live" title="Watch what the agent is doing, step by step"><Icon name="activity" size={11} /> Watch live</a>
	{/if}
{/snippet}

{#snippet stepList()}
	{#if thinking}
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre
			tabindex="0"
			aria-label="Reasoning"
			class="mt-1.5 ml-[7px] max-h-48 overflow-y-auto whitespace-pre-wrap break-words border-l border-border pl-5 font-mono text-xs leading-relaxed text-subtle"
			data-testid="thinking-trace"
		>{thinking}</pre>
	{/if}
	{#if steps.length}
	<ol class="relative mt-1 ml-[7px] space-y-0.5 border-l border-border pl-5" data-testid="steps">
		{#each steps as s (s.step_id)}
			{@const view = stepView(s)}
			<li class="rise" data-testid="step" data-tool={s.tool ?? ''}>
				<button
					type="button"
					class="pressable -ml-1 flex w-full items-center gap-2.5 rounded-md px-1 py-1 text-left hover:bg-surface"
					aria-expanded={!!openSteps[s.step_id]}
					disabled={!s.detail && !s.result && !view?.url}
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
							{view.label}{#if view.sub}<span class="text-subtle">:</span> <span class="text-fg/80" data-testid="step-sub">{view.sub}</span>{/if}{#if view.note}<span class="text-subtle"> · {view.note}</span>{/if}
						</span>
					{:else}
						<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'text-fg' : 'text-muted'}">{s.title}</span>
					{/if}
					{#if s.tool && showAll}<span class="rounded-sm border border-border px-1.5 font-mono text-micro text-subtle" style="letter-spacing:0">{s.tool}</span>{/if}
					{#if s.state !== 'running' && s.elapsed_ms}<span class="text-xs tabular-nums text-subtle">{duration(s.elapsed_ms)}</span>{/if}
				</button>
				{#if openSteps[s.step_id] && view?.url}
					<a href={view.url} target="_blank" rel="noopener noreferrer" class="my-1 ml-6 inline-flex max-w-full items-center gap-1.5 truncate text-sm text-accent hover:underline"><Icon name="link" size={12} /> <span class="truncate">{view.url}</span></a>
				{/if}
				{#if openSteps[s.step_id] && s.detail}
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre tabindex="0" aria-label="Step details" class="my-1 ml-6 max-h-52 overflow-auto whitespace-pre-wrap rounded-md border border-border bg-surface px-3 py-2 font-mono text-[12.5px] leading-relaxed text-muted" style="letter-spacing:0">{s.detail}</pre>
				{/if}
				{#if openSteps[s.step_id] && s.result}
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre tabindex="0" aria-label="Step result" data-testid="step-result" class="my-1 ml-6 max-h-52 overflow-auto whitespace-pre-wrap rounded-md border border-border bg-raised px-3 py-2 font-mono text-[12.5px] leading-relaxed text-muted" style="letter-spacing:0">{s.result}</pre>
				{/if}
			</li>
		{/each}
	</ol>
	{/if}
{/snippet}

{#if task && !cleared}
	<div class="rise space-y-3" data-testid={nested ? 'child-task' : 'task'} data-mission-cycle={cycle ?? undefined}>
		{#if nested}
			<p class="flex items-center gap-1.5 text-xs text-subtle"><Icon name="layers" size={12} /> Delegated: <span class="truncate text-muted">{task.title}</span></p>
		{/if}

		{#if cycle != null && finished}
			<!-- mission cycle: one line plus the report -->
			<div class="space-y-1" data-testid="mission-cycle">
				<button
					type="button"
					class="pressable -ml-1 inline-flex min-w-0 max-w-full items-center gap-2 rounded-full py-1 pl-1 pr-3 text-sm text-muted hover:text-fg"
					aria-expanded={hasBody ? open : undefined}
					disabled={!hasBody}
					onclick={() => (userOpen = !open)}
				>
					{#if task.status === 'failed'}<Dot state="error" />{:else}<Icon name="retry" size={13} class="shrink-0 text-subtle" />{/if}
					<span class="shrink-0 whitespace-nowrap">Mission · cycle {cycle}</span>
					<span class="shrink-0 whitespace-nowrap text-xs text-subtle">· {task.status === 'done' ? duration(elapsed) : doneHeadline}</span>
					{#if tally}<span class="hidden min-w-0 truncate text-xs text-subtle sm:inline">· {tally}</span>{/if}
					{#if hasBody}<Icon name="chevron-right" size={13} class="shrink-0 text-subtle transition-transform {open ? 'rotate-90' : ''}" />{/if}
				</button>
				{#if report}<p class="pl-6 text-sm text-fg/85" data-testid="mission-report">{report}</p>{/if}
				{#if reportLinks.length}
					<div class="pl-6">
						<button type="button" class="pressable inline-flex items-center gap-1 rounded-full py-0.5 text-xs text-accent hover:underline" aria-expanded={linksOpen} onclick={() => (linksOpen = !linksOpen)} data-testid="mission-links-toggle">
							<Icon name="link" size={11} />{reportLinks.length} link{reportLinks.length === 1 ? '' : 's'}<Icon name="chevron-right" size={11} class="transition-transform {linksOpen ? 'rotate-90' : ''}" />
						</button>
						{#if linksOpen}
							<ul class="mt-1 space-y-0.5" data-testid="mission-links">
								{#each reportLinks as u (u)}
									<li class="truncate text-xs"><a href={u} target="_blank" rel="noopener noreferrer" class="text-muted hover:text-fg hover:underline">{u.replace(/^https?:\/\//, '')}</a></li>
								{/each}
							</ul>
						{/if}
					</div>
				{/if}
				{#if open && hasBody}{@render stepList()}{/if}
			</div>
		{:else if finished}
			<FindingsCard
				{taskId}
				headline={doneHeadline}
				status={task.status === 'stopped' || recovered ? 'stopped' : task.status === 'failed' ? 'failed' : 'done'}
				{answer}
				{files}
				helpers={hermesAgents.slice(0, INLINE_FACES)}
				helperTotal={allAgents.length}
				{tally}
				hasWork={hasBody}
				{open}
				ontoggle={() => (userOpen = !open)}
				meta={metaChips}
			>
				{@render stepList()}
			</FindingsCard>
			{#if !hermesAgents.length && legacySubs.length}
				<div class="grid gap-2 sm:grid-cols-2">
					{#each legacySubs as sub (sub.id)}<SubAgentCard {sub} />{/each}
				</div>
			{/if}
		{:else}
			<!-- running / waiting: one live line, helpers with their state -->
			<div>
				<div class="flex min-w-0 flex-wrap items-center gap-x-1 gap-y-1">
					<button
						type="button"
						class="pressable -ml-1 inline-flex min-w-0 max-w-full items-center gap-2 rounded-full py-1 pl-1 pr-3 text-label text-muted hover:text-fg"
						aria-expanded={hasBody ? open : undefined}
						disabled={!hasBody}
						onclick={() => (userOpen = !open)}
						data-testid="task-live"
					>
						<Dot state={waiting ? 'waiting' : 'running'} />
						<span class="min-w-0 truncate font-normal {waiting ? '' : 'shimmer'}">{cycle != null ? `Mission · cycle ${cycle} · ` : ''}{liveLine}</span>
						{#if hasBody}
							<Icon name="chevron-right" size={14} class="shrink-0 text-subtle transition-transform {open ? 'rotate-90' : ''}" />
						{/if}
					</button>
					{@render metaChips()}
				</div>
				{#if open && hasBody}{@render stepList()}{/if}
			</div>

			{#if inlineAgents.length}
				<!-- compact: one small face per helper; the full roster lives in the left sidebar -->
				<div class="grid gap-1.5 sm:grid-cols-2" data-testid="task-agents">
					{#each inlineAgents as a (a.id)}
						{@const on = agentsPanel.main && agentsPanel.selectedId === a.id}
						<!-- one compact WorkCard per helper (design system v2); the full roster lives in the left sidebar -->
						<div class="min-w-0 rounded-card {on ? 'ring-1 ring-accent' : ''}" data-testid="agent-pill" data-agent-id={a.id} data-status={a.status} title={a.goal || a.name}>
							<WorkCard compact item={helperItem(a)} onopen={() => agentsPanel.talk(taskId, a.id)} />
							{#if a.status === 'running' && watchHref(taskId, a.id)}
								<a href={watchHref(taskId, a.id)} class="pressable mb-1 ml-2 inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs text-subtle hover:bg-hover hover:text-fg" data-testid="watch-live-helper" aria-label="Watch {a.name} live"><Icon name="activity" size={11} /> Watch live</a>
							{/if}
						</div>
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
					{#each legacySubs as sub (sub.id)}<SubAgentCard {sub} watchHref={sub.state === 'running' ? watchHref(taskId, sub.id) : ''} />{/each}
				</div>
			{/if}
		{/if}

		{#each approvals as a (a.approval_id)}
			<ApprovalCard {taskId} approval={a} />
		{/each}

		{#if recovered}
			<p class="text-sm text-subtle" data-testid="task-recovered" title={task.error}>The model hit an error, so Synus moved this work to another model and kept going.</p>
		{:else if task.status === 'failed' && task.error}
			<p class="text-sm text-danger">{task.error}</p>
		{/if}

		{#if childTasks.length}
			<div class="ml-[7px] space-y-4 border-l border-border pl-5">
				{#each childTasks as c (c.id)}<TaskBlock taskId={c.id} nested />{/each}
			</div>
		{/if}
	</div>
{/if}
