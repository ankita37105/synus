<script lang="ts">
	// One agent up close: goal, model, timings, tokens; its open approval or question inline; tabs for
	// Steps (timeline), Output (streamed text), Log (agent text, your messages, Synus notes) and Files;
	// and a message box at the bottom. Everything goes through agents.* (never the api directly).
	import { tick } from 'svelte';
	import type { ApprovalChoice, FileInfo } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { live } from '$lib/state/live.svelte';
	import { stepView } from '$lib/util/steps';
	import { isImage } from '$lib/util/files';
	import { duration } from '$lib/util/time';
	import ApprovalCard from '../ApprovalCard.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Dot from '../Dot.svelte';
	import FileCard from '../FileCard.svelte';
	import Icon from '../Icon.svelte';
	import Markdown from '../Markdown.svelte';
	import AgentControls from './AgentControls.svelte';
	import { STATUS, agentHue, disabledReason, elapsedMs, fmtCost, fmtTokens, isFinal, isTaskOpen, monogram } from './meta';

	interface Props {
		taskId: string;
		agentId: string;
		onback: () => void;
		/** back button text; the 1:1 view (sidebar) goes back to the main agent */
		backLabel?: string;
	}
	let { taskId, agentId, onback, backLabel = 'All agents' }: Props = $props();
	const wide = $derived(backLabel !== 'All agents');

	type Tab = 'steps' | 'output' | 'log' | 'files';
	const TABS: { id: Tab; label: string }[] = [
		{ id: 'steps', label: 'Steps' },
		{ id: 'output', label: 'Output' },
		{ id: 'log', label: 'Log' },
		{ id: 'files', label: 'Files' }
	];
	const uid = `ad${Math.random().toString(36).slice(2, 9)}`;

	const agent = $derived(agents.get(taskId, agentId));
	const st = $derived(agent ? STATUS[agent.status] : null);
	const final = $derived(agent ? isFinal(agent.status) : true);
	const ctx = $derived({ supported: agents.supported[taskId] !== false, taskOpen: isTaskOpen(live.tasks[taskId]) });
	const log = $derived(agents.log(taskId, agentId));
	const approval = $derived(agents.approvalFor(taskId, agentId));
	// a delegated child task's questions and files live on the child task itself
	const ownerTask = $derived(agent?.kind === 'task' ? agentId : taskId);
	const retryOf = $derived(agent?.retry_of ? agents.get(taskId, agent.retry_of) : undefined);
	const retriedAs = $derived(agents.list(taskId).filter((a) => a.retry_of === agentId));

	let tab = $state<Tab>('steps');
	let picked = false;
	$effect(() => {
		// first look: Output when the agent streamed text but ran no tools
		if (picked || !agent) return;
		picked = true;
		if (!agent.steps.length && agent.output) tab = 'output';
	});

	let now = $state(Date.now());
	$effect(() => {
		if (final || !agent?.started_at) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
	const elapsed = $derived(agent ? elapsedMs(agent, now) : 0);

	let openSteps = $state<Record<string, boolean>>({});

	// files: resolve uploaded ones to the hub's file record (FileCard shows previews and images)
	const files = $derived.by(() => {
		if (!agent) return [] as { path: string; action: 'read' | 'written'; info?: FileInfo }[];
		const known = live.files[ownerTask] ?? [];
		return agent.files.map((f) => {
			const info = f.file_id ? known.find((k) => k.id === f.file_id) : undefined;
			return { path: f.path, action: f.action, ...(info ? { info } : {}) };
		});
	});
	const screenshot = $derived([...files].reverse().find((f) => f.info && isImage(f.info.name, f.info.mime))?.info);

	// ---- tabs (WAI-ARIA tabs: arrows / Home / End move, focus follows selection) ----
	function tabKey(e: KeyboardEvent) {
		const i = TABS.findIndex((t) => t.id === tab);
		let j = -1;
		if (e.key === 'ArrowRight') j = (i + 1) % TABS.length;
		else if (e.key === 'ArrowLeft') j = (i - 1 + TABS.length) % TABS.length;
		else if (e.key === 'Home') j = 0;
		else if (e.key === 'End') j = TABS.length - 1;
		if (j < 0) return;
		e.preventDefault();
		tab = TABS[j]!.id;
		void tick().then(() => document.getElementById(`${uid}-tab-${tab}`)?.focus());
	}

	// ---- output: keep pinned to the bottom unless the user scrolled up ----
	let outEl = $state<HTMLPreElement | null>(null);
	let pinned = true;
	$effect(() => {
		void agent?.output;
		if (tab !== 'output' || !outEl || !pinned) return;
		outEl.scrollTop = outEl.scrollHeight;
	});

	// ---- approval inline (approve / deny / answer through agents.answer) ----
	const ORDER: ApprovalChoice[] = ['once', 'session', 'always', 'deny'];
	const LABEL: Record<ApprovalChoice, string> = { once: 'Approve', session: 'Allow for this session', always: 'Always allow', deny: 'Deny' };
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

	// ---- message box ----
	let draft = $state('');
	const msgWhy = $derived(agent ? disabledReason(agent, 'message', ctx) : 'This agent is no longer listed.');
	const sendingMsg = $derived(agents.busy[`${taskId}/${agentId}`] === 'message');
	async function send(e?: Event) {
		e?.preventDefault();
		const t = draft.trim();
		if (!t || msgWhy || sendingMsg) return;
		if (await agents.message(taskId, agentId, t)) draft = '';
	}

	const fmtTime = (t: number | null) => (t ? new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : '–');
</script>

<section class="flex h-full min-h-0 flex-col {wide ? 'mx-auto w-full max-w-col' : ''}" aria-labelledby="{uid}-title" data-testid="agent-detail" data-agent-id={agentId}>
	<div class="flex items-center gap-2 border-b border-border px-4 py-2.5">
		<Button variant="ghost" size="sm" onclick={onback} label={backLabel}><Icon name="chevron-right" size={14} class="rotate-180" /> {backLabel}</Button>
	</div>

	{#if !agent || !st}
		<div class="p-6 text-sm text-muted">This agent is no longer listed. It may belong to a task that was cleared.</div>
	{:else}
		<div class="min-h-0 flex-1 overflow-y-auto">
			<header class="space-y-3 px-4 pb-3 pt-4">
				<div class="flex items-start gap-3">
					<span
						class="grid h-10 w-10 shrink-0 place-items-center rounded-full text-sm font-semibold"
						style="background: hsl({agentHue(agent.id)} 60% 55% / 0.16); color: hsl({agentHue(agent.id)} 70% 68%);"
						aria-hidden="true">{monogram(agent.name)}</span
					>
					<div class="min-w-0 flex-1">
						<div class="flex flex-wrap items-center gap-2">
							<h2 class="truncate text-title" id="{uid}-title">{agent.name}</h2>
							<Badge tone={st.tone}><Dot state={st.dot} pulse={st.pulse} size={6} /> {st.label}</Badge>
							{#if agent.user_spawned}<Badge>Started by you</Badge>{/if}
							{#if agent.kind === 'task'}<Badge><Icon name="layers" size={11} /> Delegated task</Badge>{/if}
						</div>
						<p class="mt-0.5 text-xs text-subtle">
							{#if agent.role}{agent.role} · {/if}{#if agent.attempt > 1}Attempt {agent.attempt} · {/if}{agent.model || 'Model not reported'}
						</p>
					</div>
				</div>

				<p class="whitespace-pre-wrap break-words text-base" data-testid="agent-goal">{agent.goal || 'No goal reported yet.'}</p>

				{#if retryOf || retriedAs.length}
					<p class="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted">
						{#if retryOf}<span>Retry of <button type="button" class="text-accent hover:underline" onclick={() => agentsPanel.select(retryOf.id)}>{retryOf.name}</button></span>{/if}
						{#each retriedAs as r (r.id)}<span>Retried as <button type="button" class="text-accent hover:underline" onclick={() => agentsPanel.select(r.id)}>{r.name}</button></span>{/each}
					</p>
				{/if}

				<dl class="grid grid-cols-2 gap-x-4 gap-y-2 rounded-md border border-border px-3 py-2.5 text-sm sm:grid-cols-4">
					<div><dt class="text-xs text-subtle">Started</dt><dd class="tabular-nums">{fmtTime(agent.started_at)}</dd></div>
					<div><dt class="text-xs text-subtle">{final ? 'Took' : 'Elapsed'}</dt><dd class="tabular-nums">{agent.started_at ? duration(elapsed) : '–'}</dd></div>
					{#if agent.kind !== 'task'}
						<div>
							<dt class="text-xs text-subtle">Tokens</dt>
							<dd class="tabular-nums" title="{agent.tokens_in} in, {agent.tokens_out} out">{fmtTokens(agent.tokens_in)} in · {fmtTokens(agent.tokens_out)} out</dd>
						</div>
						<div><dt class="text-xs text-subtle">Cost</dt><dd class="tabular-nums">{fmtCost(agent.cost_usd) || 'Not reported'}</dd></div>
					{:else}
						<div><dt class="text-xs text-subtle">Steps</dt><dd class="tabular-nums">{agent.steps.length}</dd></div>
					{/if}
				</dl>

				<AgentControls {taskId} {agent} />

				{#if agent.error && agent.status === 'failed'}
					<p class="rounded-md border border-border px-3 py-2 text-sm text-danger" data-testid="agent-error">{agent.error}</p>
				{/if}

				{#if approval}
					{#if fullCard}
						<ApprovalCard taskId={ownerTask} {approval} compact />
					{:else}
						<div class="rounded-lg border border-[color:var(--st-waiting)] bg-surface p-3.5" role="alert" data-testid="agent-approval">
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
										class="min-h-[44px] w-full resize-none rounded-md border border-border bg-bg px-3 py-2 text-base text-fg placeholder:text-subtle focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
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
					<p class="rounded-md border border-border px-3 py-2 text-sm text-muted">This agent is waiting for an answer. The question shows in the chat.</p>
				{/if}

				{#if agent.summary}
					<div class="rounded-lg border border-border px-3.5 py-3" data-testid="agent-summary">
						<p class="eyebrow mb-1.5">Summary</p>
						<div class="text-sm"><Markdown source={agent.summary} /></div>
					</div>
				{/if}
			</header>

			<div class="sticky top-0 z-10 flex gap-1 border-b border-border bg-bg px-4" role="tablist" aria-label="Agent details" tabindex="-1" onkeydown={tabKey}>
				{#each TABS as t (t.id)}
					{@const count = t.id === 'steps' ? agent.steps.length : t.id === 'log' ? log.length : t.id === 'files' ? files.length : 0}
					<button
						type="button"
						role="tab"
						id="{uid}-tab-{t.id}"
						aria-selected={tab === t.id}
						aria-controls="{uid}-panel-{t.id}"
						tabindex={tab === t.id ? 0 : -1}
						class="pressable -mb-px border-b-2 px-2.5 py-2 text-sm {tab === t.id ? 'border-accent text-fg' : 'border-transparent text-muted hover:text-fg'}"
						onclick={() => (tab = t.id)}
					>
						{t.label}{#if count}<span class="ml-1 text-xs tabular-nums text-subtle">{count}</span>{/if}
					</button>
				{/each}
			</div>

			<div class="px-4 py-3" role="tabpanel" id="{uid}-panel-{tab}" aria-labelledby="{uid}-tab-{tab}" data-testid="agent-tab-{tab}">
				{#if tab === 'steps'}
					{#if agent.steps.length}
						<ol class="relative ml-[7px] space-y-0.5 border-l border-border pl-5">
							{#each agent.steps as s (s.step_id)}
								{@const view = stepView(s)}
								<li data-testid="agent-step" data-tool={s.tool ?? ''}>
									<button
										type="button"
										class="pressable -ml-1 flex w-full items-center gap-2.5 rounded-md px-1 py-1 text-left hover:bg-surface"
										aria-expanded={s.detail ? !!openSteps[s.step_id] : undefined}
										disabled={!s.detail}
										onclick={() => (openSteps[s.step_id] = !openSteps[s.step_id])}
									>
										<span class="flex w-4 justify-center">
											{#if s.state === 'running'}<Dot state="running" size={7} />
											{:else if s.state === 'error'}<Icon name="x" size={14} class="text-danger" />
											{:else}<Icon name="check" size={14} class="text-subtle" />{/if}
										</span>
										{#if view}<Icon name={view.icon} size={13} class="shrink-0 text-subtle" />{/if}
										<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'shimmer' : 'text-muted'}">
											{#if view}{view.label}{#if view.sub}: <span class="text-fg/80">{view.sub}</span>{/if}{:else}{s.title}{/if}
										</span>
										{#if s.tool}<span class="rounded-sm border border-border px-1.5 font-mono text-[11px] text-subtle" style="letter-spacing:0">{s.tool}</span>{/if}
										{#if s.state !== 'running' && s.elapsed_ms}<span class="text-xs tabular-nums text-subtle">{duration(s.elapsed_ms)}</span>{/if}
									</button>
									{#if openSteps[s.step_id] && s.detail}
										<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
										<pre tabindex="0" aria-label="Step details" class="my-1 ml-6 max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-surface px-3 py-2 font-mono text-[12.5px] leading-relaxed text-muted" style="letter-spacing:0">{s.detail}</pre>
									{/if}
								</li>
							{/each}
						</ol>
					{:else}
						<p class="py-4 text-sm text-subtle">{agent.status === 'queued' ? 'Not started yet.' : 'No tool calls yet.'}</p>
					{/if}
				{:else if tab === 'output'}
					{#if agent.output}
						<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
						<pre
							bind:this={outEl}
							tabindex="0"
							aria-label="Output of {agent.name}"
							onscroll={() => outEl && (pinned = outEl.scrollHeight - outEl.scrollTop - outEl.clientHeight < 24)}
							class="max-h-[50vh] overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-surface px-3 py-2.5 font-mono text-[12.5px] leading-relaxed text-muted"
							style="letter-spacing:0"
							data-testid="agent-output">{agent.output}</pre>
					{:else}
						<p class="py-4 text-sm text-subtle">No output yet.</p>
					{/if}
				{:else if tab === 'log'}
					{#if log.length}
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
					{:else}
						<p class="py-4 text-sm text-subtle">Nothing logged yet. Messages you send to this agent show here.</p>
					{/if}
				{:else if tab === 'files'}
					{#if screenshot}
						<div class="mb-3">
							<p class="eyebrow mb-1.5">Latest image</p>
							<FileCard file={screenshot} />
						</div>
					{/if}
					{#if files.length}
						<ul class="space-y-2" data-testid="agent-files">
							{#each files as f (f.path)}
								<li>
									{#if f.info && f.info !== screenshot}
										<FileCard file={f.info} />
									{:else if !f.info}
										<div class="flex items-center gap-2 rounded-md border border-border px-3 py-2 text-sm">
											<Icon name="file" size={14} class="text-subtle" />
											<span class="min-w-0 flex-1 truncate font-mono text-[12.5px]" style="letter-spacing:0" title={f.path}>{f.path}</span>
											<span class="text-xs text-subtle">{f.action === 'written' ? 'Written' : 'Read'}</span>
										</div>
									{/if}
								</li>
							{/each}
						</ul>
						{#if files.some((f) => !f.info)}
							<p class="mt-2 text-xs text-subtle">Files without a preview stay on the server. Ask the agent to send one to the chat to download it.</p>
						{/if}
					{:else}
						<p class="py-4 text-sm text-subtle">No files yet.</p>
					{/if}
				{/if}
			</div>
		</div>

		{#if agent.kind !== 'task'}
			<form class="border-t border-border px-4 py-3" onsubmit={send} data-testid="agent-message-form">
				<label for="{uid}-msg" class="sr-only">Message {agent.name}</label>
				<div class="flex items-end gap-2">
					<textarea
						id="{uid}-msg"
						data-agent-message={agent.id}
						bind:value={draft}
						rows="1"
						placeholder={msgWhy ? 'Messages are off for this agent' : agent.status === 'paused' ? `Message ${agent.name} (delivered when it resumes)` : `Message ${agent.name}`}
						aria-describedby="{uid}-msg-hint"
						aria-disabled={msgWhy ? 'true' : undefined}
						readonly={!!msgWhy}
						title={msgWhy ?? undefined}
						onkeydown={(e) => {
							if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
								e.preventDefault();
								void send();
							}
						}}
						class="max-h-40 min-h-[40px] w-full resize-none rounded-md border border-border bg-transparent px-3 py-2 text-base text-fg placeholder:text-subtle focus:border-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-accent {msgWhy ? 'cursor-not-allowed opacity-60' : ''}"
					></textarea>
					<Button variant="primary" size="md" icon type="submit" label="Send message" loading={sendingMsg} disabled={!!msgWhy || !draft.trim()}><Icon name="arrow-up" size={16} /></Button>
				</div>
				<p id="{uid}-msg-hint" class="mt-1.5 text-xs text-subtle">
					{msgWhy ?? 'Delivered at its next step; it never cuts a running tool short.'}
				</p>
			</form>
		{:else}
			<p class="border-t border-border px-4 py-3 text-xs text-subtle">This is a delegated task. You can stop it from here; its steps and questions also show in the chat.</p>
		{/if}
	{/if}
</section>
