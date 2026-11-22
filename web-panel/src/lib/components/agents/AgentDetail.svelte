<script lang="ts">
	// One helper up close, findings first: header (face, name, status, model) -> Result (its summary;
	// while it runs, one live line of what it is doing) -> Files it wrote -> "Asked to do" (the goal,
	// clamped) -> Activity (steps, output, log; open while running, folded once finished). Its open
	// approval or question shows right under the header. The message box at the bottom always works:
	// while it runs a message steers it (agents.message); once finished it starts a follow-up run in
	// the same chat (agents.followup). Everything goes through agents.* (never the api directly).
	import { tick } from 'svelte';
	import type { ApprovalChoice, FileInfo } from '$lib/api/types';
	import { fileUrl } from '$lib/api';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { live } from '$lib/state/live.svelte';
	import { stepView } from '$lib/util/steps';
	import { duration } from '$lib/util/time';
	import ApprovalCard from '../ApprovalCard.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Dot from '../Dot.svelte';
	import FileCard from '../FileCard.svelte';
	import Icon from '../Icon.svelte';
	import Markdown from '../Markdown.svelte';
	import AgentControls from './AgentControls.svelte';
	import AgentFace from './AgentFace.svelte';
	import { STATUS, baseName, disabledReason, fmtCost, isFinal, isTaskOpen, messageMode, quietStats } from './meta';

	interface Props {
		taskId: string;
		agentId: string;
		onback: () => void;
		/** back button text; the 1:1 view (sidebar) goes back to the main agent */
		backLabel?: string;
	}
	let { taskId, agentId, onback, backLabel = 'All agents' }: Props = $props();
	const wide = $derived(backLabel !== 'All agents');
	const uid = `ad${Math.random().toString(36).slice(2, 9)}`;

	const agent = $derived(agents.get(taskId, agentId));
	const st = $derived(agent ? STATUS[agent.status] : null);
	const final = $derived(agent ? isFinal(agent.status) : true);
	const ctx = $derived({ supported: agents.supported[taskId] !== false, taskOpen: isTaskOpen(live.tasks[taskId]) });
	// its log plus the replies of follow-up runs started from here
	const log = $derived(agents.conversation(taskId, agentId));
	const approval = $derived(agents.approvalFor(taskId, agentId));
	// a delegated child task's questions and files live on the child task itself
	const ownerTask = $derived(agent?.kind === 'task' ? agentId : taskId);
	const retryOf = $derived(agent?.retry_of ? agents.get(taskId, agent.retry_of) : undefined);
	const retriedAs = $derived(agents.list(taskId).filter((a) => a.retry_of === agentId));

	// no ticker: the line refreshes whenever the agent changes (each step, each token report)
	const stats = $derived(agent ? quietStats(agent, Date.now()) : '');
	const costTitle = $derived(agent && agent.kind !== 'task' ? [`${agent.tokens_in} in, ${agent.tokens_out} out`, fmtCost(agent.cost_usd)].filter(Boolean).join(' · ') : undefined);

	// ---- what it is doing right now (one line) ----
	const liveLine = $derived.by(() => {
		if (!agent) return '';
		if (agent.status === 'queued') return 'Waiting to start';
		if (agent.status === 'paused') return 'Paused. Resume it to carry on.';
		if (agent.status === 'waiting') return 'Waiting for your answer';
		const cur = [...agent.steps].reverse().find((s) => s.state === 'running');
		const v = cur ? stepView(cur) : null;
		if (v) return v.sub ? `${v.label}: ${v.sub}` : v.label;
		return agent.current_step || cur?.title || 'Working on it…';
	});

	// ---- files: written ones up front (resolved to the hub's file record when uploaded) ----
	type Row = { path: string; action: 'read' | 'written'; file_id?: string; info?: FileInfo };
	const fileRows = $derived.by<Row[]>(() => {
		if (!agent) return [];
		const known = live.files[ownerTask] ?? [];
		return agent.files.map((f) => {
			const info = f.file_id ? known.find((k) => k.id === f.file_id) : undefined;
			return { path: f.path, action: f.action, ...(f.file_id ? { file_id: f.file_id } : {}), ...(info ? { info } : {}) };
		});
	});
	const written = $derived(fileRows.filter((f) => f.action === 'written' || f.file_id));
	const readOnly = $derived(fileRows.filter((f) => f.action === 'read' && !f.file_id));
	const dirOf = (p: string) => {
		const b = baseName(p);
		return p.length > b.length ? p.slice(0, p.length - b.length).replace(/[\\/]+$/, '') : '';
	};

	// ---- goal: two lines, expandable ----
	let goalOpen = $state(false);
	let goalEl = $state<HTMLParagraphElement | null>(null);
	let goalLong = $state(false);
	$effect(() => {
		void agent?.goal;
		if (!goalEl || goalOpen) return;
		goalLong = goalEl.scrollHeight > goalEl.clientHeight + 2 || (agent?.goal ?? '').length > 220;
	});

	// ---- activity: open while it runs, folded once finished (the user's toggle wins after that) ----
	let activityOpen = $state(false);
	let activityTouched = false;
	let openSteps = $state<Record<string, boolean>>({});

	// ---- first look: running -> latest activity; finished -> top of Result ----
	let scrollEl = $state<HTMLDivElement | null>(null);
	let landed = false;
	$effect(() => {
		if (landed || !agent || !scrollEl) return;
		landed = true;
		activityOpen = !final;
		const running = !final;
		void tick().then(() => {
			if (!scrollEl) return;
			if (running) {
				const last = scrollEl.querySelector<HTMLElement>('[data-testid="agent-step"]:last-of-type') ?? scrollEl.querySelector<HTMLElement>('[data-testid="agent-activity"]');
				last?.scrollIntoView?.({ block: 'nearest' });
			} else {
				scrollEl.scrollTop = 0;
			}
		});
	});
	$effect(() => {
		// it finished while you watched: fold the activity unless you opened or closed it yourself
		if (final && !activityTouched && landed) activityOpen = false;
	});

	// ---- output: keep pinned to the bottom unless the user scrolled up ----
	let outEl = $state<HTMLPreElement | null>(null);
	let pinned = true;
	$effect(() => {
		void agent?.output;
		if (!activityOpen || !outEl || !pinned) return;
		outEl.scrollTop = outEl.scrollHeight;
	});

	// ---- approval inline (approve / deny / answer through agents.answer) ----
	const ORDER: ApprovalChoice[] = ['once', 'session', 'always', 'deny'];
	const LABEL: Record<ApprovalChoice, string> = { once: 'Allow once', session: 'Allow for this session', always: 'Always allow', deny: 'Deny' };
	const choices = $derived.by(() => {
		if (!approval) return [] as ApprovalChoice[];
		const given = approval.choices?.length ? approval.choices : (['once', 'deny'] as ApprovalChoice[]);
		const list = ORDER.filter((c) => given.includes(c));
		return list.includes('deny') ? list : [...list, 'deny' as ApprovalChoice];
	});
	// root-helper actions and vault login forms need the full card (exact action, login form)
	const fullCard = $derived(!!approval && (approval.kind === 'privileged' || approval.form === 'vault_login'));
	let reply = $state('');
	const answering = $derived(approval ? agents.busy[`${taskId}/approval:${approval.approval_id}`] : '');

	async function decide(c: ApprovalChoice) {
		if (!approval) return;
		await agents.answer(taskId, approval.approval_id, c);
	}
	async function sendAnswer(text: string) {
		if (!approval || !text.trim()) return;
		if (await agents.answer(taskId, approval.approval_id, 'once', text)) reply = '';
	}

	// ---- message box: steer while live, follow up once finished ----
	let draft = $state('');
	let followSent = $state(false);
	const mode = $derived(agent ? messageMode(agent, ctx) : null);
	const msgWhy = $derived(!agent ? 'This agent is no longer listed.' : mode === 'steer' ? disabledReason(agent, 'message', ctx) : null);
	const busyKey = $derived(agents.busy[`${taskId}/${agentId}`]);
	const sending = $derived(busyKey === 'message' || busyKey === 'followup');
	const placeholder = $derived.by(() => {
		if (!agent) return '';
		if (msgWhy) return 'Messages are off for this agent';
		if (mode === 'followup') return `Ask ${agent.name} to keep going…`;
		return agent.status === 'paused' ? `Message ${agent.name} (delivered when it resumes)` : `Message ${agent.name}`;
	});
	const hint = $derived(
		msgWhy ?? (mode === 'followup' ? (followSent ? 'Follow-up started. It shows in this chat.' : 'Starts a follow-up in this chat') : 'Delivered at its next step; it never cuts a running tool short.')
	);

	async function send(e?: Event) {
		e?.preventDefault();
		const t = draft.trim();
		if (!t || msgWhy || sending || !agent) return;
		if (mode === 'followup') {
			if (await agents.followup(taskId, agentId, t)) {
				draft = '';
				followSent = true;
			}
			return;
		}
		if (await agents.message(taskId, agentId, t)) draft = '';
	}

	const fmtTime = (t: number | null) => (t ? new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : '–');
</script>

<section class="flex h-full min-h-0 flex-col {wide ? 'mx-auto w-full max-w-col' : ''}" aria-labelledby="{uid}-title" data-testid="agent-detail" data-agent-id={agentId}>
	<div class="flex shrink-0 items-center gap-2 px-3 py-2">
		<Button variant="ghost" size="sm" onclick={onback} label={backLabel}><Icon name="chevron-right" size={14} class="rotate-180" /> {backLabel}</Button>
	</div>

	{#if !agent || !st}
		<div class="p-6 text-sm text-muted">This agent is no longer listed. It may belong to a task that was cleared.</div>
	{:else}
		<div class="min-h-0 flex-1 overflow-y-auto overscroll-contain" bind:this={scrollEl} data-testid="agent-scroll">
			<div class="space-y-5 px-4 pb-6 pt-2">
				<!-- header -->
				<header class="flex items-center gap-3">
					<AgentFace id={agent.id} name={agent.name} status={agent.status} size={36} />
					<div class="min-w-0 flex-1">
						<div class="flex min-w-0 items-center gap-2">
							<h2 class="truncate text-title" id="{uid}-title">{agent.name}</h2>
							<Badge tone={st.tone}><Dot state={st.dot} pulse={st.pulse} size={6} /> {st.label}</Badge>
						</div>
						<div class="mt-0.5 flex min-w-0 items-center gap-2 text-xs text-subtle">
							{#if agent.model}<span class="truncate rounded-sm bg-raised px-1.5 py-px font-mono text-[11px] text-muted" style="letter-spacing:0" data-testid="agent-model">{agent.model}</span>{/if}
							{#if stats}<span class="truncate tabular-nums" title={costTitle} data-testid="agent-stats">{stats}</span>{/if}
						</div>
					</div>
					<AgentControls {taskId} {agent} header />
				</header>

				{#if retryOf || retriedAs.length || agent.kind === 'task'}
					<p class="-mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-subtle">
						{#if agent.kind === 'task'}<span>Delegated task</span>{/if}
						{#if retryOf}<span>Retry of <button type="button" class="text-accent hover:underline" onclick={() => agentsPanel.select(retryOf.id)}>{retryOf.name}</button></span>{/if}
						{#each retriedAs as r (r.id)}<span>Retried as <button type="button" class="text-accent hover:underline" onclick={() => agentsPanel.select(r.id)}>{r.name}</button></span>{/each}
					</p>
				{/if}

				<!-- needs you -->
				{#if approval}
					{#if fullCard}
						<ApprovalCard taskId={ownerTask} {approval} compact />
					{:else}
						<div class="rounded-card border border-[color:var(--st-waiting)] bg-[color:var(--st-waiting-soft)] p-3.5" role="alert" data-testid="agent-approval">
							<div class="flex items-center gap-2">
								<Dot state="waiting" />
								<span class="eyebrow">{approval.kind === 'clarify' ? `${agent.name} asks you` : `${agent.name} needs your approval`}</span>
							</div>
							<p class="mt-2 whitespace-pre-wrap break-words text-base">{approval.summary}</p>
							{#if approval.command && approval.kind !== 'clarify'}
								<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
								<pre tabindex="0" aria-label="Command" class="mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-all rounded-md border border-border bg-bg px-3 py-2 font-mono text-[12.5px] text-muted" style="letter-spacing:0">{approval.command}</pre>
							{/if}
							{#if approval.kind === 'clarify'}
								{#if approval.options?.length}
									<div class="mt-3 flex flex-wrap gap-2" role="group" aria-label="Suggested answers">
										{#each approval.options as o (o)}
											<Button size="sm" disabled={!!answering} onclick={() => sendAnswer(o)}>{o}</Button>
										{/each}
									</div>
								{/if}
								<form class="mt-3 flex items-end gap-2" onsubmit={(e) => { e.preventDefault(); void sendAnswer(reply); }}>
									<textarea
										bind:value={reply}
										rows="2"
										aria-label="Your answer to {agent.name}"
										placeholder="Type your answer"
										class="min-h-[44px] w-full resize-none rounded-ctl border border-border bg-bg px-3 py-2 text-[16px] text-fg md:text-base placeholder:text-subtle focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
										onkeydown={(e) => {
											if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
												e.preventDefault();
												void sendAnswer(reply);
											}
										}}
									></textarea>
									<Button variant="primary" size="sm" type="submit" loading={!!answering} disabled={!reply.trim()}>Send</Button>
								</form>
							{:else}
								<div class="mt-3 flex flex-wrap gap-2">
									{#each choices as c (c)}
										<Button variant={c === 'once' ? 'primary' : 'secondary'} size="sm" disabled={!!answering} label="{LABEL[c]}: {approval.summary}" onclick={() => decide(c)}>{LABEL[c]}</Button>
									{/each}
								</div>
							{/if}
						</div>
					{/if}
				{:else if agent.status === 'waiting'}
					<p class="rounded-card bg-surface px-3.5 py-2.5 text-sm text-muted">This agent is waiting for an answer. The question shows in the chat.</p>
				{/if}

				<!-- result -->
				<section aria-labelledby="{uid}-result" data-testid="agent-result">
					<h3 class="eyebrow mb-2" id="{uid}-result">Result</h3>
					{#if agent.summary}
						<div class="rounded-card bg-surface px-4 py-3.5 text-base" data-testid="agent-summary"><Markdown source={agent.summary} /></div>
					{:else if !final}
						<p class="flex items-center gap-2.5 rounded-card bg-surface px-4 py-3 text-sm" data-testid="agent-live">
							<Dot state={st.dot} pulse={st.pulse} size={7} />
							<span class="min-w-0 flex-1 truncate {agent.status === 'running' ? 'shimmer' : 'text-muted'}">{liveLine}</span>
						</p>
					{:else if agent.status !== 'failed'}
						<p class="rounded-card bg-surface px-4 py-3 text-sm text-muted">
							{agent.status === 'stopped' ? 'Stopped before it reported a result.' : 'Finished without a written summary. Its output is under Activity.'}
						</p>
					{/if}
					{#if agent.summary && !final}
						<p class="mt-2 flex items-center gap-2 text-sm text-muted" data-testid="agent-live"><Dot state={st.dot} pulse={st.pulse} size={6} /><span class="min-w-0 flex-1 truncate">{liveLine}</span></p>
					{/if}
					{#if agent.error && agent.status === 'failed'}
						<p class="mt-2 rounded-card bg-[color:var(--st-error-soft)] px-4 py-3 text-sm text-danger" data-testid="agent-error">{agent.error}</p>
					{:else if agent.status === 'failed' && !agent.summary}
						<p class="rounded-card bg-surface px-4 py-3 text-sm text-muted" data-testid="agent-error">It stopped with an error. Its steps are under Activity.</p>
					{/if}
				</section>

				<!-- files -->
				{#if written.length}
					<section aria-labelledby="{uid}-files" data-testid="agent-files">
						<h3 class="eyebrow mb-2" id="{uid}-files">Files <span class="tabular-nums text-subtle">{written.length}</span></h3>
						<ul class="grid gap-2">
							{#each written as f (f.path + (f.file_id ?? ''))}
								<li data-testid="agent-file">
									{#if f.info}
										<FileCard file={f.info} />
									{:else}
										<div class="flex items-center gap-3 rounded-card border border-border bg-surface px-3.5 py-2.5">
											<Icon name="file" size={16} class="shrink-0 text-subtle" />
											<div class="min-w-0 flex-1">
												<p class="truncate text-sm text-fg" title={f.path}>{baseName(f.path) || f.path}</p>
												{#if dirOf(f.path)}<p class="truncate font-mono text-[11.5px] text-subtle" style="letter-spacing:0" title={f.path}>{dirOf(f.path)}</p>{/if}
											</div>
											{#if f.file_id}
												<a class="pressable inline-flex h-7 items-center gap-1.5 rounded-full border border-border-strong px-2.5 text-xs text-fg hover:bg-hover" href={fileUrl(f.file_id)} download={baseName(f.path) || undefined} aria-label="Download {baseName(f.path)}"><Icon name="download" size={13} /> Download</a>
											{:else}
												<span class="text-xs text-subtle" title="This file stays on the server">On the server</span>
											{/if}
										</div>
									{/if}
								</li>
							{/each}
						</ul>
						{#if written.some((f) => !f.file_id && !f.info)}
							<p class="mt-2 text-xs text-subtle">Files marked "On the server" have not been sent to the chat yet. Ask {agent.name} to send one if you need it.</p>
						{/if}
					</section>
				{/if}

				<!-- asked to do -->
				<section aria-labelledby="{uid}-goal">
					<h3 class="eyebrow mb-1.5" id="{uid}-goal">Asked to do</h3>
					<p bind:this={goalEl} class="whitespace-pre-wrap break-words text-sm text-fg-2 {goalOpen ? '' : 'line-clamp-2'}" data-testid="agent-goal">{agent.goal || 'No goal reported yet.'}</p>
					{#if goalLong || goalOpen}
						<button type="button" class="mt-1 text-xs text-accent hover:underline" aria-expanded={goalOpen} onclick={() => (goalOpen = !goalOpen)}>{goalOpen ? 'Show less' : 'Show all'}</button>
					{/if}
				</section>

				<!-- activity -->
				<details
					class="group rounded-card border border-border"
					bind:open={activityOpen}
					data-open={activityOpen ? "true" : "false"}
					data-testid="agent-activity"
				>
					<summary onclick={() => (activityTouched = true)} class="pressable flex cursor-pointer list-none items-center gap-2 rounded-card px-3.5 py-2.5 text-sm text-muted hover:text-fg [&::-webkit-details-marker]:hidden">
						<Icon name="chevron-right" size={14} class="transition-transform group-open:rotate-90" />
						<span class="flex-1">Activity</span>
						{#if agent.steps.length}<span class="text-xs tabular-nums text-subtle">{agent.steps.length} step{agent.steps.length === 1 ? '' : 's'}</span>{/if}
					</summary>
					<div class="space-y-4 border-t border-border px-3.5 py-3">
						{#if agent.steps.length}
							<ol class="relative ml-[7px] space-y-0.5 border-l border-border pl-5" aria-label="Steps">
								{#each agent.steps as s (s.step_id)}
									{@const view = stepView(s)}
									{@const more = !!(s.detail || s.result || view?.url)}
									<li data-testid="agent-step" data-tool={s.tool ?? ''}>
										<button
											type="button"
											class="pressable -ml-1 flex w-full items-center gap-2.5 rounded-md px-1 py-1 text-left hover:bg-hover"
											aria-expanded={more ? !!openSteps[s.step_id] : undefined}
											disabled={!more}
											onclick={() => (openSteps[s.step_id] = !openSteps[s.step_id])}
										>
											<span class="flex w-4 justify-center">
												{#if s.state === 'running'}<Dot state="running" size={7} />
												{:else if s.state === 'error'}<Icon name="x" size={14} class="text-danger" />
												{:else}<Icon name="check" size={14} class="text-subtle" />{/if}
											</span>
											{#if view}<Icon name={view.icon} size={13} class="shrink-0 text-subtle" />{/if}
											<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'shimmer' : 'text-muted'}">
												{#if view}{view.label}{#if view.sub}: <span class="text-fg-2">{view.sub}</span>{/if}{#if view.note}<span class="text-subtle"> · {view.note}</span>{/if}{:else}{s.title}{/if}
											</span>
											{#if s.state !== 'running' && s.elapsed_ms}<span class="text-xs tabular-nums text-subtle">{duration(s.elapsed_ms)}</span>{/if}
										</button>
										{#if openSteps[s.step_id] && more}
											<div class="my-1 ml-6 space-y-1.5">
												{#if view?.url}
													<a href={view.url} target="_blank" rel="noopener noreferrer" class="inline-flex max-w-full items-center gap-1.5 truncate text-sm text-accent hover:underline"><Icon name="link" size={12} /> <span class="truncate">{view.url}</span></a>
												{/if}
												{#if s.detail}
													<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
													<pre tabindex="0" aria-label="What it ran" class="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface px-3 py-2 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0">{s.detail}</pre>
												{/if}
												{#if s.result}
													<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
													<pre tabindex="0" aria-label="What came back" class="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface px-3 py-2 font-mono text-[12px] leading-relaxed text-subtle" style="letter-spacing:0">{s.result}</pre>
												{/if}
												{#if s.tool}<p class="font-mono text-[11px] text-subtle" style="letter-spacing:0">{s.tool}</p>{/if}
											</div>
										{/if}
									</li>
								{/each}
							</ol>
						{:else}
							<p class="text-sm text-subtle">{agent.status === 'queued' ? 'Not started yet.' : 'No steps yet.'}</p>
						{/if}

						{#if agent.output}
							<div>
								<h4 class="eyebrow mb-1.5">Output</h4>
								<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
								<pre
									bind:this={outEl}
									tabindex="0"
									aria-label="Output of {agent.name}"
									onscroll={() => outEl && (pinned = outEl.scrollHeight - outEl.scrollTop - outEl.clientHeight < 24)}
									class="max-h-[40vh] overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface px-3 py-2.5 font-mono text-[12px] leading-relaxed text-muted"
									style="letter-spacing:0"
									data-testid="agent-output">{agent.output}</pre>
							</div>
						{/if}

						{#if log.length}
							<div>
								<h4 class="eyebrow mb-1.5">Log</h4>
								<ol class="space-y-2" data-testid="agent-log">
									{#each log as l, i (i)}
										<li class="flex gap-2.5 text-sm">
											<span class="w-16 shrink-0 pt-px text-xs tabular-nums text-subtle">{fmtTime(l.at)}</span>
											{#if l.role === 'user'}
												<span class="min-w-0 flex-1 whitespace-pre-wrap break-words rounded-md bg-raised px-2.5 py-1.5"><span class="sr-only">You: </span>{l.text}</span>
											{:else if l.role === 'system'}
												<span class="min-w-0 flex-1 italic text-subtle"><span class="sr-only">Synus: </span>{l.text}</span>
											{:else}
												<span class="min-w-0 flex-1 whitespace-pre-wrap break-words text-muted">{l.text}</span>
											{/if}
										</li>
									{/each}
								</ol>
							</div>
						{/if}

						{#if readOnly.length}
							<div>
								<h4 class="eyebrow mb-1.5">Files it read</h4>
								<ul class="space-y-0.5">
									{#each readOnly as f (f.path)}
										<li class="truncate font-mono text-[12px] text-subtle" style="letter-spacing:0" title={f.path}>{f.path}</li>
									{/each}
								</ul>
							</div>
						{/if}
					</div>
				</details>
			</div>
		</div>

		{#if agent.kind !== 'task'}
			<form class="shrink-0 px-4 pb-3 pt-2" onsubmit={send} data-testid="agent-message-form" data-mode={mode ?? ''}>
				<label for="{uid}-msg" class="sr-only">Message {agent.name}</label>
				<div class="flex items-end gap-2 rounded-island border border-border bg-surface py-1.5 pl-4 pr-1.5 focus-within:border-border-strong">
					<textarea
						id="{uid}-msg"
						data-agent-message={agent.id}
						bind:value={draft}
						rows="1"
						{placeholder}
						aria-describedby="{uid}-msg-hint"
						aria-disabled={msgWhy ? 'true' : undefined}
						readonly={!!msgWhy}
						title={msgWhy ?? undefined}
						oninput={() => (followSent = false)}
						onkeydown={(e) => {
							if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
								e.preventDefault();
								void send();
							}
						}}
						class="max-h-40 min-h-[36px] w-full resize-none bg-transparent py-1.5 text-[16px] text-fg md:text-base placeholder:text-subtle focus:outline-none {msgWhy ? 'cursor-not-allowed opacity-60' : ''}"
					></textarea>
					<Button variant="primary" size="md" icon type="submit" label={mode === 'followup' ? 'Start follow-up' : 'Send message'} loading={sending} disabled={!!msgWhy || !draft.trim()}><Icon name="arrow-up" size={16} /></Button>
				</div>
				<p id="{uid}-msg-hint" class="mt-1.5 px-1 text-xs text-subtle" aria-live="polite">{hint}</p>
			</form>
		{:else}
			<p class="shrink-0 px-4 py-3 text-xs text-subtle">This is a delegated task. You can stop it from here; its steps and questions also show in the chat.</p>
		{/if}
	{/if}
</section>
