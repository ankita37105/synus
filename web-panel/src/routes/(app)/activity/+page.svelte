<script lang="ts">
	// Inbox (the old Activity page): the daily brief and what needs you from the hub's inbox
	// (approvals, blocked board items, failed runs, routine results), then what needs you live, the
	// missions that keep working, and tasks as findings rows (what each one found, not its tool log).
	import { untrack } from 'svelte';
	import { api, errMessage, fileUrl } from '$lib/api';
	import { dismissInbox, getInbox, moveBoardItem, type Inbox, type InboxItem } from '$lib/api/board';
	import { board } from '$lib/state/board.svelte';
	import { inboxSections, inboxHref, dismissIds } from '$lib/util/inbox';
	import BriefCard from '$lib/components/board/BriefCard.svelte';
	import type { Mission, SubAgent, Task } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { missions } from '$lib/state/missions.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ago, duration, ms } from '$lib/util/time';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Button from '$lib/components/Button.svelte';
	import ApprovalCard from '$lib/components/ApprovalCard.svelte';
	import { keyPoints } from '$lib/components/FindingsCard.svelte';
	import { digestLine } from '$lib/components/DigestCard.svelte';
	import { MISSION_LABEL, wakeText } from '$lib/components/MissionBar.svelte';

	type Tab = 'running' | 'done' | 'failed';
	let tab = $state<Tab>('running');

	const all = $derived(Object.values(live.tasks).sort((a, b) => ms(b.started_at) - ms(a.started_at)));
	const isActive = (t: Task) => t.status === 'running' || t.status === 'queued' || t.status === 'waiting';
	const bucket = (t: Task): Tab | null =>
		t.status === 'running' || t.status === 'queued' ? 'running' : t.status === 'done' ? 'done' : t.status === 'waiting' ? null : 'failed';
	const counts = $derived({
		running: all.filter((t) => bucket(t) === 'running').length,
		done: all.filter((t) => bucket(t) === 'done').length,
		failed: all.filter((t) => bucket(t) === 'failed').length
	});
	// finished rows: newest finish first
	const shown = $derived(
		all
			.filter((t) => bucket(t) === tab)
			.sort((a, b) => (tab === 'running' ? 0 : ms(b.finished_at ?? b.started_at) - ms(a.finished_at ?? a.started_at)))
	);
	let limit = $state(20);

	// ---- needs you: waiting tasks (with their approvals), blocked missions, helpers waiting ----
	const waitingTasks = $derived(all.filter((t) => t.status === 'waiting'));
	const blocked = $derived(
		Object.values(missions.byThread).filter((m): m is Mission => !!m && m.state === 'blocked')
	);
	const waitingAgents = $derived(
		all
			.filter((t) => isActive(t) && t.status !== 'waiting')
			.flatMap((t) => agents.needsUser(t.id))
	);
	const needsCount = $derived(waitingTasks.length + blocked.length + waitingAgents.length);

	// ---- missions ----
	const running = $derived(
		Object.values(missions.byThread)
			.filter((m): m is Mission => !!m && (m.state === 'active' || m.state === 'paused'))
			.sort((a, b) => (a.state === b.state ? b.updated_at - a.updated_at : a.state === 'active' ? -1 : 1))
	);
	// missions are loaded per chat: ask for the chats with recent work (and the newest chats) once
	const asked = new Set<string>();
	$effect(() => {
		if (!app.dataLoaded) return;
		const ids = [
			...all.slice(0, 40).map((t) => t.thread_id),
			...app.threads.slice(0, 20).map((t) => t.id)
		];
		for (const id of ids) {
			if (!id || asked.has(id) || id in missions.byThread) continue;
			asked.add(id);
			void missions.load(id);
		}
	});

	// Land on the most useful tab once on first data.
	let picked = false;
	$effect(() => {
		if (picked || !app.dataLoaded) return;
		picked = true;
		if (!counts.running && counts.done) tab = 'done';
	});

	const threadTitle = (id: string) => app.threads.find((t) => t.id === id)?.title || 'Chat';
	const nodeName = (id: string) => (id === 'cloud' ? 'Synus cloud' : (app.nodes.find((n) => n.id === id)?.name ?? 'Unknown server'));
	const dotState = (t: Task) =>
		t.status === 'waiting' ? 'waiting' : t.status === 'done' ? 'done' : t.status === 'failed' || t.status === 'stopped' ? 'error' : 'running';
	const statusLabel: Record<Task['status'], string> = {
		queued: 'Queued',
		running: 'Running',
		waiting: 'Waiting for you',
		done: 'Done',
		failed: 'Failed',
		stopped: 'Stopped'
	};

	/** the key finding of a task: its answer's first bullet, else its first line */
	function finding(t: Task): string {
		const msgs = live.messages[t.thread_id] ?? [];
		let answer = '';
		for (let i = msgs.length - 1; i >= 0; i--) {
			const m = msgs[i]!;
			if (m.role === 'assistant' && m.task_id === t.id && m.content.trim()) {
				answer = m.content;
				break;
			}
		}
		return keyPoints(answer, 1)[0] ?? digestLine(answer);
	}
	function question(a: SubAgent): string {
		const row = agents.approvalFor(a.task_id, a.id);
		return (row?.summary || row?.command || a.current_step || 'an answer').trim().slice(0, 140);
	}

	async function stop(t: Task) {
		try {
			await api.stopTask(t.id);
		} catch (e) {
			toast.err(e);
		}
	}
	// ---- the hub's inbox: approvals, blocked board items, failed runs, routine results ----
	let inbox = $state<Inbox | null>(null);
	let inboxError = $state('');
	const sections = $derived(inbox ? inboxSections(inbox.items) : []);
	async function loadInbox() {
		try {
			inbox = await getInbox();
			inboxError = '';
		} catch (e) {
			inboxError = errMessage(e);
		}
	}
	// reload when a task changes state or a board item moves (live tasks + board events)
	const inboxKey = $derived(
		Object.values(live.tasks).map((t) => t.id + t.status).join(',') +
			'|' +
			Object.values(board.boards).flatMap((b) => b.items.map((i) => i.id + i.status)).join(',')
	);
	$effect(() => {
		void inboxKey;
		untrack(() => void loadInbox());
	});
	async function unblock(itemId: string) {
		try {
			await moveBoardItem(itemId, { status: 'in_progress' });
			await loadInbox();
		} catch (e) {
			toast.err(e);
		}
	}
	async function dismiss(i: InboxItem) {
		try {
			await dismissInbox({ ids: dismissIds([i]) });
			await loadInbox();
		} catch (e) {
			toast.err(e);
		}
	}
	async function dismissAll(kind: 'failed_run' | 'routine_result') {
		try {
			await dismissInbox({ kind });
			await loadInbox();
		} catch (e) {
			toast.err(e);
		}
	}
	const sectionTitle = 'mb-2 flex items-center gap-2 text-xs font-medium uppercase tracking-wide text-subtle';
	const pill =
		'pressable inline-flex h-7 shrink-0 items-center rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg disabled:opacity-50';
</script>

<svelte:head><title>Inbox · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader title="Inbox" subtitle="What needs you, what keeps working, and what your bots found." />

	<div class="mb-8" data-testid="inbox-brief"><BriefCard /></div>

	{#if inboxError}
		<p class="mb-6 text-sm text-danger" role="alert" data-testid="inbox-error">{inboxError}</p>
	{/if}
	{#each sections as sec (sec.kind)}
		<section class="mb-8" aria-label={sec.title} data-testid={sec.testid}>
			<h2 class={sectionTitle}>
				<Dot state={sec.kind === 'failed_run' ? 'error' : sec.kind === 'routine_result' ? 'done' : 'waiting'} size={6} />
				{sec.title} <span class="tabular-nums" data-testid="inbox-count">{sec.items.length}</span>
				{#if sec.kind === 'failed_run' || sec.kind === 'routine_result'}
					{@const kind = sec.kind}
					<button type="button" class="{pill} ml-auto normal-case tracking-normal" onclick={() => dismissAll(kind)} data-testid="inbox-dismiss-all">
						{kind === 'failed_run' ? 'Dismiss all failed' : 'Dismiss all results'}
					</button>
				{/if}
			</h2>
			<ul class="divide-y divide-border rounded-card border border-border">
				{#each sec.items as i (i.id)}
					{@const href = inboxHref(i)}
					<li class="flex items-center gap-3 px-4 py-3" data-testid="inbox-item" data-kind={i.kind}>
						<div class="min-w-0 flex-1">
							<p class="truncate text-base">{i.title}{#if (i.count ?? 1) > 1} <span class="text-sm text-subtle tabular-nums" data-testid="inbox-repeat">failed {i.count} times</span>{/if}</p>
							{#if i.text}<p class="truncate text-sm {i.kind === 'blocked' ? 'text-waiting' : i.kind === 'failed_run' ? 'text-danger' : 'text-muted'}" data-testid="inbox-text">{i.text}</p>{/if}
							<p class="text-xs text-subtle">{ago(i.at)}</p>
						</div>
						{#if i.kind === 'blocked' && i.item_id}
							<button type="button" class={pill} onclick={() => unblock(i.item_id)} aria-label="Unblock {i.title}" data-testid="inbox-unblock">Unblock</button>
						{/if}
						{#if i.dismissable}
							<button type="button" class={pill} onclick={() => dismiss(i)} aria-label="Dismiss {i.title}" data-testid="inbox-dismiss">Dismiss</button>
						{/if}
						{#if href}<Button variant="secondary" size="sm" {href} label="Open {i.title}">Open</Button>{/if}
					</li>
				{/each}
			</ul>
		</section>
	{/each}

	{#if needsCount}
		<section class="mb-8" aria-label="Needs you" data-testid="activity-needs">
			<h2 class={sectionTitle}><Dot state="waiting" size={6} /> Needs you <span class="tabular-nums">{needsCount}</span></h2>
			<ul class="divide-y divide-border rounded-card border border-border">
				{#each waitingTasks as t (t.id)}
					{@const pending = live.pendingApprovals(t.id)}
					<li class="px-4 py-3">
						<div class="flex items-center gap-3">
							<Dot state="waiting" size={7} />
							<div class="min-w-0 flex-1">
								<a href="/chat/{t.thread_id}" class="block truncate text-base hover:underline">{t.title}</a>
								<p class="truncate text-sm text-subtle">{threadTitle(t.thread_id)} · {nodeName(t.node_id)} · {ago(t.started_at)}</p>
							</div>
							<Button variant="secondary" size="sm" href="/chat/{t.thread_id}" label="Respond to {t.title}">Respond</Button>
							<Button variant="ghost" size="sm" label="Stop {t.title}" onclick={() => stop(t)}>Stop</Button>
						</div>
						{#if pending.length}
							<div class="ml-[19px] mt-3 space-y-2">
								{#each pending as a (a.approval_id)}<ApprovalCard taskId={t.id} approval={a} compact />{/each}
							</div>
						{/if}
					</li>
				{/each}
				{#each blocked as m (m.thread_id)}
					<li class="px-4 py-3">
						<div class="flex items-center gap-3">
							<Dot state="waiting" size={7} />
							<div class="min-w-0 flex-1">
								<a href="/chat/{m.thread_id}" class="block truncate text-base hover:underline">{m.goal || threadTitle(m.thread_id)}</a>
								<p class="truncate text-sm text-subtle">Mission paused until you help{m.needs.length ? `: ${m.needs.join(', ')}` : ''}</p>
							</div>
							{#if m.needs.length}<Button variant="secondary" size="sm" href="/connectors">Connect</Button>{/if}
							<button type="button" class={pill} disabled={!!missions.busy[m.thread_id]} onclick={() => missions.resume(m.thread_id)}>Resume</button>
						</div>
					</li>
				{/each}
				{#each waitingAgents as a (a.task_id + '/' + a.id)}
					<li class="flex items-center gap-3 px-4 py-3">
						<Dot state="waiting" size={7} />
						<p class="min-w-0 flex-1 truncate text-sm"><span class="text-fg">{a.name}</span> <span class="text-muted">needs you: {question(a)}</span></p>
						<a
							href="/chat/{live.tasks[a.task_id]?.thread_id ?? ''}"
							class={pill}
							aria-label="Open {a.name}"
							onclick={() => agentsPanel.show(a.task_id, a.id)}>Open</a
						>
					</li>
				{/each}
			</ul>
		</section>
	{/if}

	{#if running.length}
		<section class="mb-8" aria-label="Missions" data-testid="activity-missions">
			<h2 class={sectionTitle}><Icon name="retry" size={12} /> Keeps working <span class="tabular-nums">{running.length}</span></h2>
			<ul class="divide-y divide-border rounded-card border border-border">
				{#each running as m (m.thread_id)}
					{@const cycling = all.some((t) => t.thread_id === m.thread_id && isActive(t))}
					<li class="flex items-center gap-3 px-4 py-3">
						<Dot state={m.state === 'active' ? 'running' : 'idle'} size={7} pulse={m.state === 'active'} />
						<div class="min-w-0 flex-1">
							<a href="/chat/{m.thread_id}" class="block truncate text-base hover:underline" title={m.goal}>{m.goal || threadTitle(m.thread_id)}</a>
							<p class="truncate text-sm text-subtle">
								{MISSION_LABEL[m.state]}{m.cycle ? ` · cycle ${m.cycle}` : ''}{m.state === 'active' ? ` · ${cycling ? 'working now' : wakeText(m, Date.now()) || 'waiting'}` : ''}
							</p>
							{#if m.last_report}<p class="truncate text-sm text-muted">{digestLine(m.last_report)}</p>{/if}
						</div>
						{#if m.state === 'active'}
							<button type="button" class={pill} disabled={!!missions.busy[m.thread_id]} onclick={() => missions.pause(m.thread_id)}>Pause</button>
						{:else}
							<button type="button" class={pill} disabled={!!missions.busy[m.thread_id]} onclick={() => missions.resume(m.thread_id)}>Resume</button>
						{/if}
						<button type="button" class={pill} disabled={!!missions.busy[m.thread_id]} onclick={() => missions.finish(m.thread_id)}>Stop</button>
					</li>
				{/each}
			</ul>
		</section>
	{/if}

	<Segmented
		label="Filter tasks"
		value={tab}
		onchange={(v) => {
			tab = v;
			limit = 20;
		}}
		options={[
			{ value: 'running', label: 'Running', count: counts.running },
			{ value: 'done', label: 'Done', count: counts.done },
			{ value: 'failed', label: 'Failed', count: counts.failed }
		]}
	/>

	<ul class="mt-4 divide-y divide-border border-y border-border" data-testid="activity-results">
		{#each shown.slice(0, limit) as t (t.id)}
			{@const point = tab === 'running' ? '' : finding(t)}
			{@const files = live.files[t.id] ?? []}
			<li class="rise py-3.5">
				<div class="flex items-start gap-3.5">
					<span class="mt-2"><Dot state={dotState(t)} size={7} /></span>
					<div class="min-w-0 flex-1">
						<a href="/chat/{t.thread_id}" class="block truncate text-base hover:underline">{t.title}</a>
						{#if point}<p class="mt-0.5 line-clamp-2 text-sm text-fg-2" data-testid="activity-finding">{point}</p>{/if}
						{#if t.status === 'failed' && t.error}<p class="mt-0.5 line-clamp-2 text-sm text-danger">{t.error}</p>{/if}
						<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs text-subtle">
							<span>{statusLabel[t.status]}</span>
							{#if t.parent_task_id}<span aria-hidden="true">·</span><span>delegated</span>{/if}
							<span aria-hidden="true">·</span>
							<span>{nodeName(t.node_id)}</span>
							<span aria-hidden="true">·</span>
							<span>{t.finished_at ? `took ${duration(ms(t.finished_at) - ms(t.started_at))}, ` : ''}{ago(t.finished_at ?? t.started_at)}</span>
						</p>
						{#if files.length}
							<p class="mt-1.5 flex flex-wrap gap-1.5">
								{#each files.slice(0, 3) as f (f.id)}
									<a href={fileUrl(f.id)} download={f.name} class="pressable inline-flex max-w-[14rem] items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg">
										<Icon name="file" size={11} /><span class="truncate">{f.name}</span>
									</a>
								{/each}
								{#if files.length > 3}<span class="text-xs text-subtle">+{files.length - 3}</span>{/if}
							</p>
						{/if}
					</div>
					<div class="flex shrink-0 gap-1.5">
						{#if isActive(t)}
							<Button variant="ghost" size="sm" label="Stop {t.title}" onclick={() => stop(t)}>Stop</Button>
						{:else}
							<Button variant="ghost" size="sm" href="/chat/{t.thread_id}" label="Open {t.title}">Open</Button>
						{/if}
					</div>
				</div>
			</li>
		{:else}
			<li>
				<EmptyState
					icon="activity"
					title={tab === 'running' ? 'Nothing running right now' : tab === 'done' ? 'No finished tasks yet' : 'No failed tasks'}
					body={tab === 'running' ? `Start a chat and give ${app.agentName} something to do.` : undefined}
				>
					{#if tab === 'running'}<Button href="/chat" variant="secondary" size="sm">New chat</Button>{/if}
				</EmptyState>
			</li>
		{/each}
	</ul>
	{#if shown.length > limit}
		<div class="mt-3 flex justify-center">
			<Button variant="ghost" size="sm" onclick={() => (limit += 20)}>Show more</Button>
		</div>
	{/if}
</div>
