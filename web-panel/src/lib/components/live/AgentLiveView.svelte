<script lang="ts">
	// The live work view: what one agent (the bot's own run, or a helper) is doing right now. A header
	// (who, status, elapsed, model, server, Stop), a "Now" line, the files touched, and a timeline of
	// steps: commands with their output, file reads / writes / edits with size or diff, web and
	// browser steps, delegations, and the images the agent made (click to zoom). It follows the newest
	// step until you scroll up; "Jump to live" brings you back. Data: live.steps / live.files for the
	// bot's run, agents.get(...) for a helper. Pure parts are in ./model.ts.
	import { untrack } from 'svelte';
	import { api, fileUrl } from '$lib/api';
	import type { FileInfo } from '$lib/api/types';
	import { live } from '$lib/state/live.svelte';
	import { agents } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { bots, botLook } from '$lib/state/bots.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { duration, ms } from '$lib/util/time';
	import { safeUrl } from '$lib/util/steps';
	import { KIND_ICON, fileKind } from '$lib/util/files';
	import { preview } from '$lib/state/preview.svelte';
	import { canPreview } from '$lib/util/preview';
	import BotAvatar from '../bots/BotAvatar.svelte';
	import AgentFace from '../agents/AgentFace.svelte';
	import Icon from '../Icon.svelte';
	import Dot from '../Dot.svelte';
	import ImageThumb from '../ImageThumb.svelte';
	import { followTail } from './follow';
	import {
		KIND_META,
		assignImages,
		classifyStep,
		clock,
		commandLine,
		editDiff,
		exitCode,
		fileTouches,
		hidesInput,
		isImageInfo,
		nextFollow,
		nowText,
		prettyJson,
		statusInfo,
		stepLine,
		terminalLines,
		touchStat,
		touchedFiles,
		type LiveStatus,
		type LiveStep
	} from './model';

	interface Props {
		taskId: string;
		/** a helper of the task; absent = the bot's own run */
		agentId?: string | undefined;
		/** inside the right panel: tighter, with an "Open full page" link */
		embedded?: boolean;
		/** the full page for this view (shown when embedded) */
		fullHref?: string;
	}
	let { taskId, agentId, embedded = false, fullHref = '' }: Props = $props();

	const task = $derived(live.tasks[taskId]);
	const agent = $derived(agentId ? agents.get(taskId, agentId) : undefined);
	// a helper not known yet (page opened directly): fetch the task's agents once
	$effect(() => {
		if (agentId && !untrack(() => agents.get(taskId, agentId))) void agents.load(taskId);
	});

	const steps = $derived<LiveStep[]>(agent ? agent.steps : (live.steps[taskId] ?? []));
	const status = $derived<LiveStatus>(agent ? agent.status : (task?.status ?? 'queued'));
	const info = $derived(statusInfo(status));
	const found = $derived(agentId ? !!agent : !!task);

	const bot = $derived.by(() => {
		if (!task) return undefined;
		const thread = app.threads.find((t) => t.id === task.thread_id);
		return bots.byId(task.bot_id) ?? bots.botOf(thread) ?? undefined;
	});
	const name = $derived(agent ? agent.name : (bot?.name ?? 'Synus'));
	const goal = $derived(agent ? agent.goal : (task?.title ?? ''));
	const model = $derived.by(() => {
		const m = (agent?.model || task?.model || '').trim();
		if (!m) return '';
		if (m === 'auto') return 'Auto';
		return task?.auto && !agent?.model ? `Auto · ${m}` : m;
	});
	const server = $derived(task?.node_id === 'cloud' ? 'Synus cloud' : (app.nodes.find((n) => n.id === task?.node_id)?.name ?? ''));
	const startedAt = $derived(agent ? (agent.started_at ?? 0) : ms(task?.started_at));
	const endedAt = $derived(agent ? agent.ended_at : ms(task?.finished_at) || null);

	// a clock only while there is something to count
	let now = $state(Date.now());
	$effect(() => {
		if (!info.open) return;
		now = Date.now();
		const id = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(id);
	});
	const elapsed = $derived(startedAt ? Math.max(0, (endedAt ?? now) - startedAt) : 0);

	// ---- files and images ----
	const known = $derived.by<FileInfo[]>(() => {
		const all = live.files[taskId] ?? [];
		if (!agent) return all;
		return all.filter((f) => agent.files.some((x) => x.file_id === f.id));
	});
	const touched = $derived(touchedFiles(steps, known, agent?.files ?? []));
	const pics = $derived(assignImages(steps, known.filter(isImageInfo)));

	// ---- latest streamed text (the agent's own words), shown small and never announced ----
	const text = $derived.by(() => {
		if (!info.open) return '';
		let t = '';
		if (agent) t = agent.output;
		else if (task) {
			const m = (live.messages[task.thread_id] ?? []).find((x) => x.task_id === taskId && x.streaming);
			t = m ? ((live.thinking[m.id] ?? '') || m.content) : '';
		}
		t = t.trim();
		return t.length > 1200 ? `…${t.slice(-1200)}` : t;
	});

	const nowLine = $derived(nowText(steps, status));
	const lastId = $derived(steps[steps.length - 1]?.step_id ?? '');
	let toggled = $state<Record<string, boolean>>({});
	// the newest step is open (its output is what you came for); the user's own toggle wins
	const isOpen = (id: string) => toggled[id] ?? id === lastId;

	// ---- auto-follow ----
	let scroller = $state<HTMLDivElement | null>(null);
	let content = $state<HTMLDivElement | null>(null);
	let follow = $state(true);
	let lastTop = 0;
	function toBottom() {
		if (!scroller) return;
		scroller.scrollTop = scroller.scrollHeight;
		lastTop = scroller.scrollTop;
	}
	function onScroll() {
		if (!scroller) return;
		follow = nextFollow(follow, scroller, lastTop);
		lastTop = scroller.scrollTop;
	}
	function jump() {
		follow = true;
		toBottom();
	}
	$effect(() => {
		const el = content;
		if (!el || typeof ResizeObserver === 'undefined') return;
		const ro = new ResizeObserver(() => {
			if (untrack(() => follow && info.open)) toBottom();
		});
		ro.observe(el);
		return () => ro.disconnect();
	});
	// a run that is already over opens at the top
	$effect(() => {
		if (scroller && !untrack(() => info.open)) scroller.scrollTop = 0;
	});

	// ---- stop ----
	let stopping = $state(false);
	const canStop = $derived(info.open && (agent ? agent.can.includes('stop') : !!task));
	async function stop() {
		if (stopping) return;
		stopping = true;
		try {
			if (agent && agentId) await agents.stop(taskId, agentId);
			else await api.stopTask(taskId);
		} catch (e) {
			toast.err(e);
		} finally {
			stopping = false;
		}
	}

	const pill: Record<string, string> = {
		running: 'background:var(--st-running-soft);color:var(--st-running)',
		waiting: 'background:var(--st-waiting-soft);color:var(--st-waiting)',
		done: 'background:var(--st-done-soft);color:var(--st-done)',
		error: 'background:var(--st-error-soft);color:var(--st-error)',
		idle: 'background:var(--surface);color:var(--muted)'
	};

	const clip = (t: string, n: number) => (t.length > n ? `${t.slice(0, n - 1)}…` : t);
	const stepMs = (s: LiveStep) => (s.state === 'running' ? (s.started_at ? Math.max(0, now - s.started_at) : 0) : s.elapsed_ms);
</script>

{#snippet imageRow(files: FileInfo[])}
	<div class="mt-1.5 ml-6 flex flex-wrap gap-2" data-testid="live-images">
		{#each files as f (f.id)}<ImageThumb id={f.id} name={f.name} mime={f.mime} />{/each}
	</div>
{/snippet}

{#snippet box(label: string, body: string, tone: 'in' | 'out' = 'in')}
	<div class="mt-1 ml-6">
		<p class="mb-0.5 text-micro uppercase tracking-wide text-subtle">{label}</p>
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre tabindex="0" aria-label={label} class="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border px-3 py-2 font-mono text-[12.5px] leading-relaxed text-muted {tone === 'out' ? 'bg-raised' : 'bg-surface'}" style="letter-spacing:0">{body}</pre>
	</div>
{/snippet}

{#if !found}
	<div class="flex h-full min-h-0 flex-col items-center justify-center gap-2 px-6 text-center" data-testid="live-missing">
		<Icon name="activity" size={22} class="text-subtle" />
		<p class="text-label">Nothing to watch here</p>
		<p class="max-w-xs text-sm text-muted">This run is not loaded on this device. Open the chat to see what it did.</p>
	</div>
{:else}
	<section class="flex h-full min-h-0 flex-col bg-bg" data-testid="live-view" data-status={status} data-kind={agent ? 'agent' : 'task'} aria-label="Live work of {name}">
		<header class="shrink-0 space-y-2 border-b border-border px-4 py-3">
			<div class="flex min-w-0 items-center gap-3">
				{#if agent}
					<AgentFace id={agent.id} {name} status={agent.status} size={32} cut="var(--bg)" />
				{:else}
					<BotAvatar look={botLook(bot)} size={32} label={name} />
				{/if}
				<div class="min-w-0 flex-1">
					<h2 class="truncate text-label" data-testid="live-name">{name}</h2>
					{#if goal}<p class="truncate text-sm text-muted" title={goal}>{goal}</p>{/if}
				</div>
				<span class="inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium" style={pill[info.tone]} data-testid="live-status" data-tone={info.tone}>
					<Dot state={info.tone} size={6} />{info.label}
				</span>
				{#if canStop}
					<button
						type="button"
						class="pressable inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border border-border-strong px-3 text-sm text-fg hover:bg-hover disabled:opacity-50"
						disabled={stopping}
						aria-label="Stop {name}"
						data-testid="live-stop"
						onclick={stop}
					><Icon name="stop" size={13} /> Stop</button>
				{/if}
				{#if embedded && fullHref}
					<a href={fullHref} class="pressable grid h-8 w-8 shrink-0 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="Open the live view full page" title="Open full page" data-testid="live-full"><Icon name="external" size={15} /></a>
				{/if}
			</div>
			<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-subtle" data-testid="live-meta">
				{#if startedAt}<span class="inline-flex items-center gap-1 tabular-nums" data-testid="live-elapsed"><Icon name="clock" size={12} /><span class="sr-only">Elapsed </span>{clock(elapsed)}</span>{/if}
				{#if model}<span class="inline-flex min-w-0 items-center gap-1" data-testid="live-model"><Icon name="bolt" size={12} /><span class="sr-only">Model </span><span class="truncate">{model}</span></span>{/if}
				{#if server}<span class="inline-flex min-w-0 items-center gap-1" data-testid="live-server"><Icon name="server" size={12} /><span class="sr-only">Server </span><span class="truncate">{server}</span></span>{/if}
				<span class="tabular-nums">{steps.length} {steps.length === 1 ? 'step' : 'steps'}</span>
			</div>
		</header>

		<div class="flex shrink-0 items-center gap-2 border-b border-border px-4 py-2 text-sm" data-testid="live-now">
			<Dot state={info.tone} />
			<span class="text-subtle">Now</span>
			<!-- one polite announcement per step change (never per token) -->
			<span class="min-w-0 flex-1 truncate {status === 'running' ? 'text-fg' : 'text-muted'}" role="status" aria-live="polite" aria-atomic="true" title={nowLine} data-testid="live-now-text">{nowLine}</span>
		</div>

		{#if touched.length}
			<div class="shrink-0 border-b border-border px-4 py-2" data-testid="live-files">
				<p class="mb-1 text-micro uppercase tracking-wide text-subtle">Files touched</p>
				<ul class="flex gap-1.5 overflow-x-auto pb-0.5" aria-label="Files touched">
					{#each touched as f (f.name)}
						{@const chip = `pressable inline-flex max-w-[14rem] shrink-0 items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted hover:bg-surface hover:text-fg`}
						<li class="shrink-0" data-testid="live-file" data-action={f.action}>
							{#if f.info && canPreview(f.info.name, f.info.mime)}
								<button type="button" class={chip} title="{f.path} · preview" onclick={() => f.info && preview.show(f.info)}><Icon name={KIND_ICON[fileKind(f.name, f.info.mime)]} size={12} /><span class="truncate">{f.name}</span><span class="text-subtle">{f.action === 'written' ? 'written' : 'read'}</span></button>
							{:else if f.info}
								<a href={fileUrl(f.info.id)} download={f.name} class={chip} title="{f.path} · download"><Icon name={KIND_ICON[fileKind(f.name, f.info.mime)]} size={12} /><span class="truncate">{f.name}</span><span class="text-subtle">{f.action === 'written' ? 'written' : 'read'}</span></a>
							{:else}
								<span class="inline-flex max-w-[14rem] items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted" title={f.path}><Icon name={KIND_ICON[fileKind(f.name)]} size={12} /><span class="truncate">{f.name}</span><span class="text-subtle">{f.action === 'written' ? 'written' : 'read'}</span></span>
							{/if}
						</li>
					{/each}
				</ul>
			</div>
		{/if}

		<div class="relative min-h-0 flex-1">
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div
				bind:this={scroller}
				class="h-full overflow-y-auto overscroll-contain outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
				role="region"
				aria-label="Steps, newest last"
				tabindex="0"
				data-testid="live-scroll"
				onscroll={onScroll}
			>
				<div bind:this={content} class="px-4 py-3">
					{#if !steps.length}
						<p class="flex items-center gap-2 py-6 text-sm text-muted" data-testid="live-empty">
							{#if info.open}<Dot state="running" /> Waiting for the first step…{:else if !agent && !live.caughtUp}<Dot state="running" /> Loading this run's steps…{:else}No steps were recorded for this run.{/if}
						</p>
					{:else}
						<ol class="relative ml-[7px] space-y-1 border-l border-border pl-4" aria-label="Steps" data-testid="live-steps">
							{#each steps as s (s.step_id)}
								{@const kind = classifyStep(s)}
								{@const line = stepLine(s)}
								{@const touches = fileTouches(s)}
								{@const isCmd = kind === 'command' || kind === 'code'}
								{@const term = isCmd ? terminalLines(s) : []}
								{@const diff = kind === 'file-edit' ? editDiff(s) : null}
								{@const url = safeUrl(((s.detail ?? '').match(/https?:\/\/[^"\s\\,\]}]+/) ?? [''])[0]!)}
								{@const showIn = !!s.detail && !hidesInput(s) && !isCmd && !touches.length}
								{@const showOut = !!s.result && !isCmd && !(kind === 'file-edit' && !!diff)}
								{@const body = isCmd || touches.length > 0 || showIn || showOut || !!url}
								{@const open = body && isOpen(s.step_id)}
								{@const code = isCmd && s.state !== 'running' ? exitCode(s.result) : null}
								<li class="rise" data-testid="live-step" data-kind={kind} data-state={s.state} data-tool={s.tool ?? ''}>
									<button
										type="button"
										class="pressable -ml-1 flex w-full items-center gap-2 rounded-md px-1 py-1 text-left hover:bg-surface disabled:cursor-default disabled:hover:bg-transparent"
										aria-expanded={body ? open : undefined}
										disabled={!body}
										onclick={() => (toggled[s.step_id] = !open)}
									>
										<span class="flex w-4 shrink-0 justify-center">
											{#if s.state === 'running'}<Dot state="running" size={7} label="Running" />
											{:else if s.state === 'error'}<Icon name="x" size={14} class="text-danger" /><span class="sr-only">Failed</span>
											{:else}<Icon name="check" size={14} class="text-subtle" /><span class="sr-only">Done</span>{/if}
										</span>
										<Icon name={KIND_META[kind].icon} size={14} class="shrink-0 text-subtle" />
										<span class="min-w-0 flex-1 truncate text-sm {s.state === 'running' ? 'text-fg' : 'text-muted'}">
											{#if isCmd}
												{line.label}{#if commandLine(s)}<span class="text-subtle">:</span> <span class="font-mono text-[12.5px] text-fg/85" style="letter-spacing:0" data-testid="live-step-sub">{clip(commandLine(s), 90)}</span>{/if}
											{:else}
												{line.label}{#if line.sub}<span class="text-subtle">:</span> <span class="text-fg/85" data-testid="live-step-sub">{line.sub}</span>{/if}{#if line.note && s.state !== 'running'}<span class="text-subtle"> · {line.note}</span>{/if}
											{/if}
										</span>
										{#if touches[0] && touchStat(touches[0])}<span class="shrink-0 font-mono text-xs tabular-nums text-subtle" style="letter-spacing:0" data-testid="live-step-stat">{touchStat(touches[0])}</span>{/if}
										{#if code !== null && code !== 0}<span class="shrink-0 rounded-sm border border-border px-1.5 font-mono text-micro text-danger" style="letter-spacing:0">exit {code}</span>{/if}
										{#if stepMs(s) >= 1000}<span class="shrink-0 text-xs tabular-nums text-subtle">{duration(stepMs(s))}</span>{/if}
										{#if body}<Icon name="chevron-right" size={13} class="shrink-0 text-subtle transition-transform {open ? 'rotate-90' : ''}" />{/if}
									</button>

									{#if open}
										{#if isCmd}
											<div class="mt-1 ml-6" data-testid="live-terminal">
												<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
												<pre
													tabindex="0"
													aria-label="Command output"
													use:followTail={s.state === 'running'}
													class="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-raised px-3 py-2 font-mono text-[12.5px] leading-relaxed"
													style="letter-spacing:0">{#each term as l, i (i)}<span class={l.kind === 'cmd' ? 'text-fg' : 'text-muted'}>{#if l.kind === 'cmd'}<span class="select-none text-accent">$ </span>{/if}{l.text}</span>{'\n'}{/each}{#if s.state === 'running' && !term.some((l) => l.kind === 'out')}<span class="text-subtle">Waiting for output…</span>{/if}</pre>
											</div>
										{/if}
										{#if touches.length}
											<ul class="mt-1 ml-6 space-y-0.5 text-sm" data-testid="live-step-files">
												{#each touches as t (t.path)}
													<li class="flex min-w-0 items-center gap-2">
														<Icon name="file" size={13} class="shrink-0 text-subtle" />
														<span class="min-w-0 flex-1 break-all font-mono text-[12.5px] text-fg/85" style="letter-spacing:0">{t.path}</span>
														<span class="shrink-0 text-xs text-subtle">{t.action === 'written' ? (kind === 'file-edit' ? 'edited' : 'written') : 'read'}</span>
													</li>
												{/each}
											</ul>
										{/if}
										{#if diff}
											<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
											<pre tabindex="0" aria-label="Changes" data-testid="live-diff" class="mt-1 ml-6 max-h-52 overflow-auto rounded-md border border-border bg-surface py-1 font-mono text-[12.5px] leading-relaxed" style="letter-spacing:0">{#each diff as d, i (i)}<span class="block whitespace-pre px-3 {d.kind === 'add' ? 'bg-[var(--st-done-soft)] text-fg' : d.kind === 'del' ? 'bg-[var(--st-error-soft)] text-fg' : d.kind === 'meta' ? 'text-subtle' : 'text-muted'}">{d.text || ' '}</span>{/each}</pre>
										{/if}
										{#if url}
											<a href={url} target="_blank" rel="noopener noreferrer" class="mt-1 ml-6 inline-flex max-w-full items-center gap-1.5 text-sm text-accent hover:underline"><Icon name="link" size={12} /><span class="truncate">{url}</span></a>
										{/if}
										{#if showIn}{@render box('Input', prettyJson(s.detail ?? ''), 'in')}{/if}
										{#if showOut}{@render box('Output', s.result ?? '', 'out')}{/if}
									{/if}
									{#if pics.byStep[s.step_id]?.length}{@render imageRow(pics.byStep[s.step_id]!)}{/if}
								</li>
							{/each}
							{#if pics.rest.length}
								<li class="rise" data-testid="live-step" data-kind="image" data-state="done">
									<p class="flex items-center gap-2 px-1 py-1 text-sm text-muted"><Icon name="image" size={14} class="text-subtle" /> Images made</p>
									{@render imageRow(pics.rest)}
								</li>
							{/if}
						</ol>
					{/if}

					{#if text}
						<div class="mt-3" data-testid="live-text">
							<p class="mb-0.5 text-micro uppercase tracking-wide text-subtle">Latest text</p>
							<p class="whitespace-pre-wrap break-words rounded-md border border-border bg-surface px-3 py-2 text-sm leading-relaxed text-muted">{text}</p>
						</div>
					{/if}
					{#if agent?.error || (!agent && task?.status === 'failed' && task.error)}
						<p class="mt-3 text-sm text-danger" data-testid="live-error">{agent?.error ?? task?.error}</p>
					{/if}
				</div>
			</div>

			{#if !follow && info.open}
				<button
					type="button"
					class="pressable absolute bottom-3 left-1/2 inline-flex h-8 -translate-x-1/2 items-center gap-1.5 rounded-full border border-border-strong bg-panel px-3 text-sm text-fg shadow-pop hover:bg-hover"
					data-testid="live-jump"
					onclick={jump}
				><Icon name="arrow-down" size={13} /> Jump to live</button>
			{/if}
		</div>
	</section>
{/if}
