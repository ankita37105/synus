<script module lang="ts">
	// One chat of a bot (its main chat or an extra thread) inside the bot-first shell: header,
	// timeline, composer and the right panel (Threads, Helpers, Files, Routines, Settings).
	// Moved from routes/(app)/chat/[id]/+page.svelte in Phase 1; the internals are unchanged.
	// agent panel bookkeeping that outlives a chat switch: the
	// "needs you" questions already announced ("taskId/agentId/approvalId")
	const notified = new Set<string>();
	// the first chat opened in this page load asks the hub for unread counts itself
	let coldChecked = false;
</script>

<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api, ApiError, type FileInfo } from '$lib/api';
	import { resolveRun } from '$lib/state/runtarget';
	import { prefs } from '$lib/state/prefs.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { deepLink, isMessageHash } from '$lib/state/deeplink.svelte';
	import { sendInThread } from '$lib/state/chat';
	import { toast } from '$lib/state/toast.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import type { SendPayload } from '$lib/api/types';
	import MessageBubble from '$lib/components/MessageBubble.svelte';
	import TaskBlock, { missionCycle } from '$lib/components/TaskBlock.svelte';
	import FailedRunsGroup from '$lib/components/FailedRunsGroup.svelte';
	import { steerNote } from '$lib/util/steer';
	import { buildTimeline } from '$lib/util/timeline';
	import { foldChat, staleFailure } from '$lib/util/chatFold';
	import { ms } from '$lib/util/time';
	import { stampsFor } from '$lib/util/timeLabel';
	import PlanLanes from '$lib/components/PlanLanes.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import FilesPanel from '$lib/components/FilesPanel.svelte';
	import TaskAnnouncer from '$lib/components/TaskAnnouncer.svelte';
	import PreviewPanel from '$lib/components/PreviewPanel.svelte';
	import { preview } from '$lib/state/preview.svelte';
	import { autoPreview } from '$lib/util/preview';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import AgentsPanel from '$lib/components/agents/AgentsPanel.svelte';
	import AgentDetail from '$lib/components/agents/AgentDetail.svelte';
	import type { Digest, SubAgent } from '$lib/api/types';
	import { missions, threadSettings } from '$lib/state/missions.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import MissionBar from '$lib/components/MissionBar.svelte';
	import DigestCard from '$lib/components/DigestCard.svelte';
	import SystemTimelineLine from '$lib/components/cards/SystemTimelineLine.svelte';
	import { systemMetaOf } from '$lib/api/systemMeta';
	import SetupChecklist from '$lib/components/SetupChecklist.svelte';
	import type { Bot } from '$lib/api/types';
	import RightPanel from '$lib/components/shell/RightPanel.svelte';
	import PanelEmpty from '$lib/components/shell/PanelEmpty.svelte';
	import ThreadsTab from '$lib/components/shell/ThreadsTab.svelte';
	import RoutinesTab from '$lib/components/shell/RoutinesTab.svelte';
	import OverviewTab from '$lib/components/shell/OverviewTab.svelte';
	import BoardTab from '$lib/components/board/BoardTab.svelte';
	import WorkLogTab from '$lib/components/board/WorkLogTab.svelte';
	import BotSettingsPanel from '$lib/components/bots/BotSettingsPanel.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import CallWidget from '$lib/components/voice/CallWidget.svelte';
	import { botHref, botLook, plainPreview } from '$lib/state/bots.svelte';
	import { shellPanel, type ShellTab } from '$lib/state/panel.svelte';
	import type { PanelTab } from '$lib/components/shell/panel';
	import AgentLiveView from '$lib/components/live/AgentLiveView.svelte';
	import { liveRoute } from '$lib/components/live/watch';

	interface Props {
		threadId: string;
		/** the bot this chat belongs to (null on an older hub without bots) */
		bot: Bot | null;
	}
	let { threadId, bot }: Props = $props();
	/** the bot's name everywhere the chat speaks about it */
	const botName = $derived(bot?.name || app.agentName);

	const id = $derived(threadId);
	const thread = $derived(app.threads.find((t) => t.id === id));
	const messages = $derived(live.messages[id] ?? []);
	const tasks = $derived(Object.values(live.tasks).filter((t) => t.thread_id === id));
	const activeTasks = $derived(
		tasks.filter((t) => t.status === 'running' || t.status === 'queued' || t.status === 'waiting')
	);
	const running = $derived(activeTasks.length > 0);
	const project = $derived(app.projects.find((p) => p.id === thread?.project_id));
	// the server the latest task of this chat ran on (falls back to the chat's own server)
	const lastTask = $derived([...tasks].sort((a, b) => Number(b.started_at) - Number(a.started_at))[0]);
	const onCloud = $derived((lastTask?.node_id || thread?.node_id) === 'cloud');
	const node = $derived(app.nodes.find((n) => n.id === (lastTask?.node_id || thread?.node_id)));
	const serverTask = $derived(
		[...tasks]
			.filter((t) => !t.parent_task_id && t.node_id && t.node_id !== 'cloud')
			.sort((a, b) => Number(b.started_at) - Number(a.started_at))[0]
	);
	// a chat that ran on a server stays on it (the cloud is never remembered on a chat): the composer shows a locked server chip
	const threadNodeId = $derived(
		thread?.node_id && thread.node_id !== 'cloud'
			? thread.node_id
			: (serverTask?.node_id ?? null)
	);

	// files: the agent's creations show as download cards under its reply; the panel lists everything
	let loadedFiles = $state<FileInfo[]>([]);
	let filesOpen = $state(false);
	// chat files plus files helpers wrote that reached the hub (FilesPanel lists both)
	const fileCount = $derived(
		new Set([
			...loadedFiles.map((f) => f.id),
			...live.filesOfThread(id).map((f) => f.id),
			...agents
				.tasksWithAgents(id)
				.flatMap((tid) => agents.list(tid))
				.flatMap((a) => (a.files ?? []).filter((f) => f.action === 'written' && f.file_id).map((f) => f.file_id!))
		]).size
	);
	const repliedTasks = $derived(new Set(messages.filter((m) => m.role === 'assistant' && m.task_id && m.content.trim()).map((m) => m.task_id!)));
	// A message sent while a task runs joins that task: its timeline shows once, under the first
	// message, and its files once, under its last reply.
	const firstUserOfTask = $derived.by(() => {
		const out = new Map<string, string>();
		for (const m of messages) if (m.role === 'user' && m.task_id && !out.has(m.task_id)) out.set(m.task_id, m.id);
		return out;
	});
	const lastReplyOfTask = $derived.by(() => {
		const out = new Map<string, string>();
		for (const m of messages) if (m.role === 'assistant' && m.task_id && m.content.trim()) out.set(m.task_id, m.id);
		return out;
	});

	// the preview panel belongs to the chat it was opened in
	$effect(() => {
		void id;
		untrack(() => preview.close());
	});
	const previewOpen = $derived(!!preview.file && (!preview.file.thread_id || preview.file.thread_id === id));
	// a web page or SVG the agent creates while you watch this chat opens in the panel by itself
	let seenFiles = new Set<string>();
	let seenThread = '';
	$effect(() => {
		const list = live.filesOfThread(id);
		const threadId = id;
		untrack(() => {
			if (seenThread !== threadId) {
				seenThread = threadId;
				seenFiles = new Set(list.map((f) => f.id));
				return;
			}
			for (const f of list) {
				if (seenFiles.has(f.id)) continue;
				seenFiles.add(f.id);
				const t = f.task_id ? live.tasks[f.task_id] : undefined;
				const active = t && (t.status === 'running' || t.status === 'queued' || t.status === 'waiting');
				if (active && autoPreview(f.name, f.mime)) preview.show(f, { auto: true });
			}
		});
	});

	// ---- agent panel (docs/agent-panel-contract.md section 9) ----
	// desktop (>= lg): a right side column; smaller: a bottom sheet; ?agents=1: full screen
	let desktop = $state(typeof matchMedia === 'function' ? matchMedia('(min-width: 1024px)').matches : true);
	onMount(() => {
		if (typeof matchMedia !== 'function') return;
		const mq = matchMedia('(min-width: 1024px)');
		const on = () => (desktop = mq.matches);
		on();
		mq.addEventListener?.('change', on);
		return () => mq.removeEventListener?.('change', on);
	});
	const agentTasks = $derived(agents.tasksWithAgents(id));
	// the panel's task, when it belongs to this chat
	const panelTaskId = $derived(
		agentsPanel.taskId && (live.tasks[agentsPanel.taskId]?.thread_id === id || agentTasks.includes(agentsPanel.taskId))
			? agentsPanel.taskId
			: null
	);
	const panelShown = $derived(agentsPanel.open && !!panelTaskId);
	// 1:1 view with one subagent (opened from the sidebar roster) replaces the conversation
	const talking = $derived(agentsPanel.main && !!panelTaskId);
	const agentsFull = $derived(panelShown && agentsPanel.full);
	// PreviewPanel wins the side slot (and the phone screen) when both are asked for
	const agentsSide = $derived(panelShown && !agentsFull && desktop && !previewOpen);
	const agentsSheet = $derived(panelShown && !agentsFull && !desktop && !previewOpen);

	// the URL asks for the full-screen view: applied once this chat's agents are known
	const urlFull = $derived(page.url.searchParams.get('agents') === '1');
	const urlAgent = $derived(page.url.searchParams.get('agent'));
	let pendingFull = $state(false);
	function applyFull(taskId: string, agentId: string | null) {
		if (!agentsPanel.open || agentsPanel.taskId !== taskId) agentsPanel.show(taskId, agentId);
		else if (agentId !== agentsPanel.selectedId) agentsPanel.select(agentId);
		if (!agentsPanel.full) agentsPanel.setFull(true);
	}
	// URL -> state (only when the URL changes)
	$effect(() => {
		const want = urlFull;
		const aid = urlAgent;
		untrack(() => {
			if (want) {
				const t = panelTaskId ?? agentTasks[0];
				if (t) {
					pendingFull = false;
					applyFull(t, aid);
				} else pendingFull = true;
			} else {
				pendingFull = false;
				if (agentsPanel.full) agentsPanel.setFull(false);
			}
		});
	});
	// a deep link opened before the chat's agents arrived
	$effect(() => {
		if (!pendingFull) return;
		const t = agentTasks[0];
		if (!t) return;
		untrack(() => {
			pendingFull = false;
			applyFull(t, page.url.searchParams.get('agent'));
		});
	});
	// state -> URL (replaceState: no history entry per click)
	$effect(() => {
		const full = agentsFull;
		const sel = agentsPanel.selectedId;
		untrack(() => {
			if (pendingFull) return;
			const url = new URL(page.url);
			if (full) {
				url.searchParams.set('agents', '1');
				if (sel) url.searchParams.set('agent', sel);
				else url.searchParams.delete('agent');
			} else {
				url.searchParams.delete('agents');
				url.searchParams.delete('agent');
			}
			if (url.search === page.url.search) return;
			void goto(url.pathname + url.search + url.hash, { replaceState: true, keepFocus: true, noScroll: true });
		});
	});
	// another chat: the panel stays with the chat it was opened in
	let panelThread = '';
	$effect(() => {
		const threadId = id;
		untrack(() => {
			if (panelThread && panelThread !== threadId && agentsPanel.open && !urlFull) agentsPanel.close();
			if (panelThread && panelThread !== threadId && agentsPanel.main && agentsPanel.taskId && live.tasks[agentsPanel.taskId]?.thread_id !== threadId && agents.threads[agentsPanel.taskId] !== threadId) agentsPanel.leave();
			panelThread = threadId;
		});
	});
	// (re)load the server's view whenever the panel opens on a task
	$effect(() => {
		const t = panelShown || talking ? panelTaskId : null;
		if (t) untrack(() => void agents.load(t));
	});
	function closeAgents() {
		agentsPanel.close();
	}
	// header toggle: the newest task of this chat that has agents
	function toggleAgents() {
		if (panelShown) closeAgents();
		else if (agentTasks[0]) agentsPanel.show(agentTasks[0]);
	}
	const agentTotal = $derived(agentTasks[0] ? agents.summary(agentTasks[0]).total : 0);

	// No auto-open: every agent already shows in the left sidebar roster, nested under its main
	// agent, so the chat keeps its full width. The header "Agents" button still opens the panel.

	// needs-you notice: a toast once per waiting agent (and a browser notification while the tab is
	// hidden, only when permission was already granted elsewhere), plus the inline bar below
	const waitingAgents = $derived(agentTasks.flatMap((t) => agents.needsUser(t)));
	function question(a: SubAgent): string {
		const row = agents.approvalFor(a.task_id, a.id);
		return (row?.summary || row?.command || a.current_step || 'an answer').trim().slice(0, 140);
	}
	$effect(() => {
		const list = waitingAgents;
		untrack(() => {
			for (const a of list) {
				const k = `${a.task_id}/${a.id}/${a.pending_approval ?? ''}`;
				if (notified.has(k)) continue;
				notified.add(k);
				const text = `${a.name} needs you: ${question(a)}`;
				toast.warn(text);
				notifyBrowser(a, text);
			}
		});
	});
	function notifyBrowser(a: SubAgent, body: string) {
		if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return;
		if (typeof document === 'undefined' || !document.hidden) return;
		try {
			const n = new Notification(thread?.title || 'Synus', { body, tag: `synus-agent-${a.task_id}-${a.id}` });
			n.onclick = () => {
				window.focus();
				agentsPanel.show(a.task_id, a.id);
				n.close();
			};
		} catch {
			// some browsers only allow notifications from a service worker: the toast is enough
		}
	}

	// tasks not attached to a user message (mission cycles, scheduled / recovered runs) are placed
	// among the messages by start time (timeline).
	// Delegated child tasks render nested under their parent instead.
	const orphanTasks = $derived(
		tasks.filter(
			(t) =>
				!(t.parent_task_id && live.tasks[t.parent_task_id]) &&
				!messages.some((m) => m.role === 'user' && m.task_id === t.id) &&
				!(missionCycle(t.title) != null && repliedTasks.has(t.id))
		)
	);
	/** messages and the reply-less runs, in time order; failed runs in a row fold into one line */
	const timeline = $derived(buildTimeline(messages, orphanTasks));
	/** centered "Today 1:55 PM" labels: above the first row and after a gap of 15+ minutes */
	const stamps = $derived(
		stampsFor(
			timeline.map((it) => (it.kind === 'msg' ? ms(it.m.created_at) : it.kind === 'task' ? ms(it.t.started_at) : ms(it.tasks[0]?.started_at)))
		)
	);
	/** a mission cycle's reply is shown by its compact TaskBlock (one line + report), in place, once */
	const isCycleReply = (m: { task_id?: string | null }) => !!m.task_id && missionCycle(live.tasks[m.task_id]?.title) != null;

	// ---- folding (chatFold.ts): the head of a long chat and long runs of mission cycles fold into
	// one line each; failures older than an hour are cleared from the chat ----
	let openEarlier = $state(false);
	let openCycles = $state<Set<string>>(new Set());
	$effect(() => {
		void id;
		untrack(() => {
			openEarlier = false;
			openCycles = new Set();
		});
	});
	type TItem = (typeof timeline)[number];
	const itemKey = (it: TItem) => (it.kind === 'msg' ? it.m.id : it.kind === 'task' ? 't:' + it.t.id : 'g:' + it.tasks[0]!.id);
	/** when the user last wrote here (ms): a failure is only cleared once the user got past it */
	const lastUserAt = $derived(
		messages.reduce((at, m) => (m.role === 'user' && m.author_kind !== 'bot' ? Math.max(at, ms(m.created_at)) : at), 0)
	);
	/** failed runs cleared from the chat: older than an hour and the user wrote since (chatFold.ts) */
	const clearedIds = $derived.by(() => {
		const now = Date.now();
		const out = new Set<string>();
		for (const t of tasks) if (!t.parent_task_id && staleFailure(t, lastUserAt, now)) out.add(t.id);
		return out;
	});
	/** a run that is working or waits for the user (approval, question) is never folded away */
	const needsEyes = (taskId: string | null | undefined): boolean => {
		if (!taskId) return false;
		const st = live.tasks[taskId]?.status;
		return st === 'running' || st === 'queued' || st === 'waiting' || (live.approvals[taskId]?.length ?? 0) > 0;
	};
	const foldRows = $derived.by(() => {
		const out: { key: string; it: TItem; idx: number; user: boolean; cycle: boolean; taskId: string | null; pinned: boolean }[] = [];
		timeline.forEach((it, idx) => {
			if (it.kind === 'task' && clearedIds.has(it.t.id)) return;
			if (it.kind === 'failed' && it.tasks.every((t) => clearedIds.has(t.id))) return;
			if (it.kind === 'msg' && it.m.role === 'assistant' && !it.m.content.trim() && it.m.task_id && clearedIds.has(it.m.task_id)) return;
			const taskId = it.kind === 'msg' ? (it.m.task_id ?? null) : it.kind === 'task' ? it.t.id : null;
			out.push({
				key: itemKey(it),
				it,
				idx,
				user: it.kind === 'msg' && it.m.role === 'user' && it.m.author_kind !== 'bot',
				cycle: (it.kind === 'msg' && isCycleReply(it.m)) || (it.kind === 'task' && missionCycle(it.t.title) != null),
				taskId,
				pinned: needsEyes(taskId)
			});
		});
		return out;
	});
	// while the reader is scrolled up, the fold boundary must not move past what they are reading
	let foldKeep = $state<string | null>(null);
	const folded = $derived(foldChat(foldRows, openEarlier, openCycles, { keepFrom: foldKeep }));
	$effect(() => {
		if (stick) {
			foldKeep = null;
			return;
		}
		untrack(() => {
			if (foldKeep) return;
			const first = folded.find((e) => e.kind !== 'earlier');
			foldKeep = first ? (first.kind === 'row' ? first.key : (first.rows[0]?.key ?? null)) : null;
		});
	});
	/** open every fold, then find the element again (a link may point into a folded part) */
	async function unfoldFor(find: () => Element | null): Promise<Element | null> {
		let el = find();
		if (el) return el;
		openEarlier = true;
		const keys = new Set(openCycles);
		for (const r of foldRows) if (r.cycle) keys.add(`cycles:${r.key}`);
		openCycles = keys;
		await tick();
		el = find();
		return el;
	}
	const isCycleRow = (r: { it: TItem }) => (r.it.kind === 'msg' && isCycleReply(r.it.m)) || (r.it.kind === 'task' && missionCycle(r.it.t.title) != null);
	function cycleCount(rows: { it: TItem }[]): number {
		const ids = new Set<string>();
		for (const r of rows) {
			if (r.it.kind === 'msg' && r.it.m.task_id) ids.add(r.it.m.task_id);
			else if (r.it.kind === 'task') ids.add(r.it.t.id);
		}
		return ids.size;
	}
	const ATTACH_RE = /\[Attached file:[^\]]*\]/g;
	/** the folded head in a few lines: what the user asked, how much ran, the latest result */
	function earlierSummary(rows: { it: TItem; user: boolean }[]) {
		const msgs = rows.flatMap((r) => (r.it.kind === 'msg' ? [r.it.m] : []));
		const asks = rows
			.flatMap((r) => (r.user && r.it.kind === 'msg' ? [plainPreview(r.it.m.content.replace(ATTACH_RE, ''))] : []))
			.filter(Boolean)
			.slice(-4)
			.map((t) => (t.length > 110 ? `${t.slice(0, 109)}…` : t));
		const latest = [...msgs].reverse().find((m) => m.role === 'assistant' && m.content.trim());
		const latestText = latest ? plainPreview(latest.content) : '';
		const times = rows
			.map((r) => (r.it.kind === 'msg' ? ms(r.it.m.created_at) : r.it.kind === 'task' ? ms(r.it.t.started_at) : ms(r.it.tasks[0]?.started_at)))
			.filter(Boolean);
		return {
			asks,
			latest: latestText.length > 220 ? `${latestText.slice(0, 219)}…` : latestText,
			messages: msgs.filter((m) => m.role !== 'system').length,
			cycles: cycleCount(rows.filter(isCycleRow)),
			from: times.length ? Math.min(...times) : 0,
			to: times.length ? Math.max(...times) : 0
		};
	}
	const shortWhen = (t: number) => (t ? new Date(t).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : '');
	const lastAssistantId = $derived([...messages].reverse().find((m) => m.role === 'assistant')?.id);
	const lastUser = $derived([...messages].reverse().find((m) => m.role === 'user'));

	// docked helpers live in the right panel's Helpers tab
	$effect(() => {
		if (agentsSide) untrack(() => shellPanel.show('helpers'));
	});
	function closePanel() {
		if (shellPanel.tab === 'helpers' && agentsPanel.open) agentsPanel.close();
		drilled = null;
		shellPanel.close();
	}
	// the run the Live tab watches: the newest running top-level task of this chat, else (while the tab is open) the newest one
	const liveTaskId = $derived.by(() => {
		const top = tasks.filter((t) => !t.parent_task_id).sort((a, b) => Number(b.started_at) - Number(a.started_at));
		return (top.find((t) => activeTasks.includes(t)) ?? (shellPanel.tab === 'live' ? top[0] : undefined))?.id;
	});
	const panelTabs = $derived<PanelTab[]>([
		{ id: 'overview', label: 'Overview' },
		{ id: 'threads', label: 'Threads' },
		{ id: 'helpers', label: 'Helpers', count: agentTotal || undefined },
		{ id: 'files', label: 'Files', count: fileCount || undefined },
		{ id: 'routines', label: 'Routines' },
		{ id: 'board', label: 'Board' },
		{ id: 'log', label: 'Work log' },
		{ id: 'settings', label: 'Settings' },
		// the live work view: only while this chat has a run going (stays while you are looking at it)
		...(liveTaskId ? [{ id: 'live', label: 'Live' }] : [])
	]);
	// "See all" in the Overview drills into a full tab with a ‹ Overview back button
	let drilled = $state<string | null>(null);
	let drillOpen = $state<string | undefined>(undefined);
	function drillTo(tab: ShellTab, open?: string) {
		drilled = tab;
		drillOpen = open;
		shellPanel.setTab(tab);
	}
	function backToOverview() {
		drilled = null;
		drillOpen = undefined;
		shellPanel.setTab('overview');
	}
	let panelTab = $state<string>(shellPanel.tab);
	$effect(() => {
		panelTab = shellPanel.tab;
	});
	$effect(() => {
		const t = panelTab as ShellTab;
		untrack(() => {
			if (t !== shellPanel.tab) shellPanel.setTab(t);
			// leaving the Helpers tab closes the docked helpers view
			if (t !== 'helpers' && agentsPanel.open && !agentsFull && desktop) agentsPanel.close();
			if (t === 'helpers' && !agentsPanel.open && agentTasks[0]) agentsPanel.show(agentTasks[0]);
		});
	});
	// the right panel (not while a file preview takes the side, or the helpers fill the screen)
	const rightShown = $derived(shellPanel.open && !previewOpen && !agentsFull && !(agentsSheet && shellPanel.tab === 'helpers'));

	let loading = $state(true);
	let notFound = $state(false);
	let scroller = $state<HTMLDivElement | null>(null);
	let stick = true;
	/** new content arrived while the reader is scrolled up: shows the floating "New messages" pill */
	let newBelow = $state(false);

	async function load(threadId: string) {
		loading = !live.messages[threadId];
		notFound = false;
		void api
			.files(threadId)
			.then((list) => {
				if (id !== threadId) return;
				loadedFiles = list;
				live.mergeFiles(list);
			})
			.catch(() => {});
		try {
			live.mergeMessages(threadId, await api.messages(threadId));
		} catch (e) {
			if (e instanceof ApiError && e.status === 404) notFound = true;
			else toast.err(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		const current = id;
		if (current) untrack(() => void load(current));
		// a link to a message (#m-<id>) lands on it: following the stream would scroll it away
		stick = !untrack(() => isMessageHash(page.url.hash));
		newBelow = false;
	});
	// opening a message of this chat from the palette: same, stop following until the reader returns
	let seenJump = deepLink.nonce;
	$effect(() => {
		const n = deepLink.nonce;
		if (n === seenJump) return;
		seenJump = n;
		stick = false;
		void landOn(deepLink.id);
	});
	$effect(() => {
		const hash = page.url.hash;
		if (loading || !isMessageHash(hash)) return;
		untrack(() => void landOn(hash.slice(1)));
	});
	async function landOn(anchor: string) {
		if (!anchor || document.getElementById(anchor)) return; // mounted: the bubble scrolls itself
		if (!messages.some((m) => `m-${m.id}` === anchor)) return;
		const el = await unfoldFor(() => document.getElementById(anchor));
		el?.scrollIntoView?.({ block: 'center' });
	}

	/** smooth scrolling, unless the reader asked the OS for less motion */
	const scrollBehavior = (): ScrollBehavior =>
		typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth';
	// Follow the stream unless the reader scrolled up.
	const signature = $derived(
		`${messages.length}:${messages.at(-1)?.content.length ?? 0}:${activeTasks.length}:${activeTasks.map((t) => (live.steps[t.id]?.length ?? 0) + (live.approvals[t.id]?.length ?? 0) + (live.subagents[t.id]?.length ?? 0)).join(',')}`
	);
	$effect(() => {
		void signature;
		if (!stick) {
			if (!loading) newBelow = true;
			return;
		}
		newBelow = false;
		void tick().then(() => scroller?.scrollTo({ top: scroller.scrollHeight, behavior: scrollBehavior() }));
	});
	function onscroll() {
		if (!scroller) return;
		stick = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 140;
		if (stick) newBelow = false;
	}
	function jumpToNew() {
		stick = true;
		newBelow = false;
		scroller?.scrollTo({ top: scroller.scrollHeight, behavior: scrollBehavior() });
		// the pill unmounts: keep keyboard focus in the conversation instead of losing it to <body>
		scroller?.focus({ preventScroll: true });
	}

	// Screen-reader status: "<Bot> replied" once per completed assistant message (never per streamed token).
	const lastDoneId = $derived.by(() => {
		for (let i = messages.length - 1; i >= 0; i--) {
			const m = messages[i]!;
			if (m.role !== 'assistant' || !m.content.trim()) continue;
			const t = m.task_id ? live.tasks[m.task_id] : undefined;
			if (t && (t.status === 'running' || t.status === 'queued' || t.status === 'waiting')) continue;
			return m.id;
		}
		return undefined;
	});
	let announced: { thread: string; id: string | undefined } | null = null;
	let repliedNote = $state('');
	$effect(() => {
		const cur = lastDoneId;
		const th = id;
		if (loading) return;
		if (!announced || announced.thread !== th) {
			announced = { thread: th, id: cur };
			repliedNote = '';
			return;
		}
		if (cur && cur !== announced.id) repliedNote = `${botName} replied`;
		announced = { thread: th, id: cur };
	});

	async function send(p: SendPayload) {
		stick = true;
		return sendInThread(id, p);
	}
	// ---- voice call (components/voice): same run choice as a retry, text from the transcript ----
	let callOpen = $state(false);
	let callBtn = $state<HTMLButtonElement>();
	async function sendSpoken(text: string): Promise<boolean> {
		const run = resolveRun({
			models: app.models,
			secrets: app.secrets,
			nodes: app.nodes,
			pinnedNodeId: project?.node_id ?? null,
			threadNodeId,
			serverPref: prefs.serverId,
			secretId: prefs.secretId,
			model: prefs.model
		});
		stick = true;
		return sendInThread(id, { content: text, nodeId: run.nodeId, secretId: run.secretId, model: run.model, mode: 'fast' });
	}
	function endCall() {
		callOpen = false;
		void tick().then(() => callBtn?.focus());
	}
	async function stop() {
		await Promise.all(
			activeTasks.map((t) => api.stopTask(t.id).catch((e) => toast.err(e)))
		);
	}
	async function retry() {
		if (!lastUser || running) return;
		// same choice the composer would make (the chat's project keeps its server)
		const run = resolveRun({
			models: app.models,
			secrets: app.secrets,
			nodes: app.nodes,
			pinnedNodeId: project?.node_id ?? null,
			threadNodeId,
			serverPref: prefs.serverId,
			secretId: prefs.secretId,
			model: prefs.model
		});
		stick = true;
		await sendInThread(id, {
			content: lastUser.content,
			nodeId: run.nodeId,
			secretId: run.secretId,
			model: run.model,
			mode: tasks.find((t) => t.id === lastUser.task_id)?.mode ?? 'fast'
		});
	}

	// ---- mission, Bypass, "while you were away" (docs/autonomy-contract.md section 5) ----
	const mission = $derived(missions.get(id));
	const bypass = $derived(threadSettings.isBypass(id));
	$effect(() => {
		const threadId = id;
		if (!threadId) return;
		untrack(() => {
			if (!(threadId in missions.byThread)) void missions.load(threadId);
			if (!(threadId in threadSettings.bypass)) void threadSettings.load(threadId);
		});
		return () => {
			if (unread.active === threadId) unread.active = null;
		};
	});

	// "While you were away": once per chat visit, when the hub counts unread finished tasks here.
	// The chat is marked read only after that check (and once the bottom is in view); the card
	// stays on screen until dismissed or the chat changes.
	let digest = $state<Digest | null>(null);
	let digestLimit = $state(5);
	/** the chat whose unread check finished (marking read waits for it) */
	let checked = $state('');
	$effect(() => {
		const threadId = id;
		if (!threadId) return;
		untrack(() => {
			digest = null;
			checked = '';
			const known = unread.count(threadId);
			// the first chat of a page load may open before the sidebar fetched the counts
			const count: Promise<number> =
				known > 0 || coldChecked
					? Promise.resolve(known)
					: api
							.unread()
							.then((m) => m[threadId] ?? 0)
							.catch(() => 0);
			coldChecked = true;
			void count.then((n) => {
				if (id !== threadId) return;
				checked = threadId;
				if (n <= 0) return;
				digestLimit = Math.min(n, 8);
				void api
					.digest(threadId, unread.seenSeq(threadId))
					.then((d) => {
						if (id === threadId) digest = d;
					})
					.catch(() => {});
			});
		});
	});
	// the bottom of the conversation came into view: the chat counts as read from now on
	let bottom = $state<HTMLDivElement | null>(null);
	$effect(() => {
		const el = bottom;
		const root = scroller;
		const threadId = id;
		if (!el || !root || checked !== threadId || typeof IntersectionObserver === 'undefined') return;
		const io = new IntersectionObserver(
			(entries) => {
				if (!entries.some((e) => e.isIntersecting) || loading || id !== threadId) return;
				unread.active = threadId;
				void unread.markRead(threadId);
			},
			{ root, threshold: 0 }
		);
		io.observe(el);
		return () => io.disconnect();
	});
	async function openTask(taskId: string) {
		stick = false;
		const el = await unfoldFor(() => scroller?.querySelector(`[data-task-anchor="${CSS.escape(taskId)}"]`) ?? null);
		el?.scrollIntoView({ behavior: scrollBehavior(), block: 'start' });
	}

	// header floats over the conversation unless a banner/mission bar sits under it
	const floatTop = $derived(!bypass && !mission);
	const runsOn = $derived(onCloud ? 'Synus cloud' : (node?.name ?? ''));
	const headQuiet =
		'pressable inline-flex h-8 coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full px-2 text-xs text-subtle hover:bg-hover hover:text-fg';

	const headBtn =
		'pressable inline-flex h-7 coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full border border-border px-2.5 text-xs text-muted hover:border-border-strong hover:bg-hover hover:text-fg';

	const STARTERS = [
		'Research my top 5 competitors and write a short report',
		'Set up a nightly backup of my projects folder',
		'Build a landing page and deploy it with nginx and HTTPS'
	];
	let composer = $state<Composer | null>(null);
	onMount(() => {
		composer?.focus();
		const f = () => composer?.focus();
		window.addEventListener('synus:new-chat', f);
		return () => window.removeEventListener('synus:new-chat', f);
	});
</script>

<svelte:head><title>{thread?.title ?? 'Chat'} · Synus</title></svelte:head>

<!-- files a run made: one compact line that opens the Files panel (no cards in the chat) -->
{#snippet fileStack(files: FileInfo[])}
	{#if files.length}
		<button
			type="button"
			class="label inline-flex items-center gap-2 rounded-full border border-border px-3.5 py-1.5 coarse:min-h-11 text-left text-muted transition-colors hover:bg-surface hover:text-fg"
			data-testid="more-files"
			onclick={() => (filesOpen = true)}
		>
			<Icon name="file" size={13} />
			{files.length} {files.length === 1 ? 'file' : 'files'} · open Files
		</button>
	{/if}
{/snippet}

<div class="flex h-full">
<div class="flex h-full min-w-0 flex-1 flex-col">
	<TaskAnnouncer {tasks} />
	{#if talking && panelTaskId && agentsPanel.selectedId}
		<div class="flex min-h-0 flex-1 flex-col" data-testid="agent-talk">
			{#key agentsPanel.selectedId}
				<AgentDetail taskId={panelTaskId} agentId={agentsPanel.selectedId} backLabel={`Back to ${botName}`} onback={() => agentsPanel.leave()} />
			{/key}
		</div>
	{:else}
	<header class="relative z-10 flex shrink-0 items-center justify-between gap-2 px-3 md:gap-3 md:px-6" style="height: calc(3.5rem + env(safe-area-inset-top)); padding-top: calc(0.25rem + env(safe-area-inset-top)); {floatTop ? 'margin-bottom: calc(-3.5rem - env(safe-area-inset-top))' : ''}" data-testid="chat-header">
		<!-- content scrolls under a soft blurred top -->
		{#if floatTop}<div class="pointer-events-none absolute inset-x-0 top-0 -z-10 bg-gradient-to-b from-bg from-40% to-transparent" style="height: calc(5rem + env(safe-area-inset-top)); -webkit-mask-image: linear-gradient(#000 55%, transparent); mask-image: linear-gradient(#000 55%, transparent); backdrop-filter: blur(10px)" aria-hidden="true"></div>{/if}
		<a href="/bots" class="pressable flex h-11 w-11 shrink-0 items-center justify-center rounded-full border border-border bg-surface/80 text-fg shadow-sm backdrop-blur-md hover:bg-hover md:hidden" aria-label="All bots" data-testid="back-to-bots"><Icon name="chevron-left" size={18} /></a>
		<div class="flex min-w-0 items-center gap-2 max-md:flex-1 max-md:justify-center md:absolute md:left-1/2 md:max-w-[40%] md:-translate-x-1/2">
			{#if bot}
				<button type="button" class="pressable flex min-w-0 items-center gap-2 rounded-full border border-border bg-bg/80 py-1.5 pl-1.5 pr-3.5 shadow-sm backdrop-blur-md hover:bg-hover coarse:min-h-11 md:h-[42px] md:py-1" onclick={() => shellPanel.toggle('settings')} aria-label={runsOn ? `${bot.name} settings. Runs on ${runsOn}` : `${bot.name} settings`} data-testid="chat-bot" title={runsOn ? `Runs on ${runsOn}` : undefined}>
					<BotAvatar look={botLook(bot)} size="sm" />
					<span class="truncate text-sm font-medium text-fg">{bot.name}</span>
				</button>
			{/if}
			<h1 class="min-w-0 truncate text-label text-muted {bot ? 'sr-only' : ''}">{thread?.kind === 'dm' ? (bot ? '' : thread?.title) : thread?.title || 'Chat'}<span class="sr-only">{thread?.kind === 'dm' && bot ? `Chat with ${bot.name}` : ''}</span></h1>
		</div>
		<span class="inline-flex shrink-0 items-center gap-1.5 text-xs text-subtle">
			{#if project}<span class="hidden items-center gap-1.5 px-1 xl:inline-flex"><Icon name="folder" size={12} /> {project.name}</span>{/if}
			{#if onCloud}
				<span class="hidden items-center gap-1.5 px-1 xl:inline-flex"><Icon name="globe" size={12} /> Synus cloud</span>
			{:else if node}
				<span class="hidden items-center gap-1.5 px-1 sm:inline-flex">
					<Dot state={node.status === 'online' ? 'done' : 'idle'} size={6} label={node.status === 'online' ? 'Server online:' : 'Server offline:'} />
					{node.name}
				</span>
			{/if}
			<button
				type="button"
				class={headBtn}
				aria-pressed={prefs.detail === 'all'}
				title={prefs.detail === 'all' ? 'Showing every step. Click to show key findings only.' : 'Showing key findings. Click to show every step.'}
				data-testid="detail-toggle"
				aria-label={prefs.detail === 'all' ? 'All steps' : 'Key findings'}
				onclick={() => prefs.setDetail(prefs.detail === 'all' ? 'key' : 'all')}
			>
				<Icon name="layers" size={12} /> <span class="hidden xl:inline">{prefs.detail === 'all' ? 'All steps' : 'Key findings'}</span>
			</button>
			<button type="button" class="{headQuiet} max-[379px]:hidden" data-testid="files-button" onclick={() => (filesOpen = true)}>
				<Icon name="file" size={12} /> <span class="sr-only xl:not-sr-only">Files</span>{#if fileCount}<span class="text-subtle tabular-nums" data-testid="files-count">{fileCount}</span>{/if}
			</button>
			{#if agentTotal}
				<button type="button" class="{headQuiet} {panelShown ? 'bg-raised !text-fg' : ''}" aria-pressed={panelShown} data-testid="agents-button" onclick={toggleAgents}>
					{#if waitingAgents.length}<Dot state="waiting" size={6} />{:else}<Icon name="users" size={12} />{/if} <span class="sr-only xl:not-sr-only">Agents</span><span class="text-subtle tabular-nums">{agentTotal}</span>
				</button>
			{/if}
			{#if bot}
				<button type="button" bind:this={callBtn} class="{headBtn} h-9 w-9 bg-bg/80 shadow-sm backdrop-blur-md coarse:h-11 max-md:h-11 max-md:w-11 {callOpen ? 'border-border-strong bg-raised !text-fg' : ''}" aria-expanded={callOpen} aria-label={callOpen ? 'End voice chat' : 'Start voice chat'} title={callOpen ? 'End voice chat' : 'Start voice chat'} data-testid="voice-chat-start" onclick={() => (callOpen = !callOpen)}>
					<Icon name="mic" size={16} />
				</button>
			{/if}
			<button type="button" class="{headBtn} h-9 w-9 bg-bg/80 shadow-sm backdrop-blur-md coarse:h-11 max-md:h-11 max-md:w-11 {rightShown ? 'border-border-strong bg-raised !text-fg' : ''}" aria-pressed={rightShown} aria-label="Side panel" data-testid="panel-toggle" onclick={() => (rightShown ? closePanel() : shellPanel.show(shellPanel.tab))}>
				<Icon name="sidebar-right" size={16} />
			</button>
		</span>
	</header>
	{#if callOpen && bot}
		{#key id}
			<CallWidget botName={bot.name} look={botLook(bot)} {messages} {running} send={sendSpoken} onend={endCall} onopenchat={jumpToNew} />
		{/key}
	{/if}
	{#if bypass}
		<div class="flex shrink-0 items-center justify-between gap-3 border-b border-waiting bg-waiting-soft px-5 py-1 text-xs md:px-6" role="status" data-testid="bypass-banner">
			<span class="inline-flex min-w-0 items-start gap-2 text-fg"><Icon name="shield" size={12} class="mt-[2px] shrink-0" /><span class="min-w-0 break-words">Bypass is on: commands run without asking</span></span>
			<button type="button" class="pressable shrink-0 rounded-full px-2 py-0.5 coarse:min-h-11 coarse:min-w-11 text-fg underline-offset-2 hover:underline disabled:opacity-50" disabled={!!threadSettings.busy[id]} onclick={() => threadSettings.setBypass(id, false)} data-testid="bypass-off">Turn off</button>
		</div>
	{/if}
	{#if mission}<MissionBar threadId={id} {running} onreply={() => composer?.focus()} />{/if}

	<div class="relative min-h-0 flex-1">
	<div class="sr-only" role="status" aria-live="polite" aria-atomic="true" data-testid="chat-announcer">{newBelow ? 'New messages' : repliedNote}</div>
	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<div bind:this={scroller} {onscroll} tabindex="0" role="region" aria-label="Conversation" class="h-full scroll-pt-20 overflow-y-auto">
		<div class="mx-auto w-full max-w-col space-y-5 px-5 pb-10 {floatTop ? 'pt-20' : 'pt-6'}" style={floatTop ? 'padding-top: calc(5rem + env(safe-area-inset-top))' : undefined}>
			{#if loading}
				<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
			{:else if notFound}
				<EmptyState icon="chat" title="Chat not found" body="It may have been deleted. Start a new one from the sidebar." />
			{:else if !messages.length && !tasks.length && bot}
				<!-- a bot's main chat before the first message -->
				<div class="rise flex flex-col items-center pt-[12vh] text-center" data-testid="chat-empty">
					<BotAvatar look={botLook(bot)} size={56} class="mb-5" />
					<p class="text-[26px] font-semibold leading-tight tracking-tighter">What should {bot.name} do?</p>
					{#if bot.label}<p class="mt-2 text-sm text-muted">{bot.label}</p>{/if}
					<div class="mt-6 w-full text-left empty:hidden"><SetupChecklist /></div>
					<ul class="mt-6 flex flex-wrap justify-center gap-2" aria-label="Suggested tasks">
						{#each STARTERS as st (st)}
							<li><button type="button" class="pressable rounded-full border border-border px-3.5 py-1.5 coarse:min-h-11 text-sm text-muted hover:border-border-strong hover:bg-surface hover:text-fg" onclick={() => composer?.setText(st)}>{st}</button></li>
						{/each}
					</ul>
				</div>
			{:else}
				{#each folded as entry (entry.key)}
					{#if entry.kind === 'earlier'}
						{@const sum = earlierSummary(entry.rows)}
						<section class="rise rounded-[20px] border border-border px-4 py-3" data-testid="chat-earlier" aria-label="Earlier in this chat">
							<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
								<span class="text-sm font-medium text-fg">Earlier in this chat</span>
								<span class="text-xs text-subtle">
									{sum.messages} message{sum.messages === 1 ? '' : 's'}{#if sum.cycles} · {sum.cycles} cycle{sum.cycles === 1 ? '' : 's'}{/if}{#if sum.from} · {shortWhen(sum.from)} – {shortWhen(sum.to)}{/if}
								</span>
								<span class="flex-1"></span>
								<button type="button" class="pressable rounded-full px-2.5 py-1 text-xs text-muted hover:bg-hover hover:text-fg coarse:min-h-11" onclick={() => (openEarlier = true)} data-testid="chat-earlier-open">Show all</button>
							</div>
							{#if sum.asks.length}
								<p class="mt-2 text-xs text-subtle">You asked</p>
								<ul class="mt-0.5 space-y-0.5 text-sm text-muted">
									{#each sum.asks as a, i (i)}<li class="truncate" title={a}>• {a}</li>{/each}
								</ul>
							{/if}
							{#if sum.latest}
								<p class="mt-2 text-xs text-subtle">Latest result</p>
								<p class="mt-0.5 line-clamp-2 text-sm text-muted" title={sum.latest}>{sum.latest}</p>
							{/if}
						</section>
					{:else if entry.kind === 'cycles'}
						{@const n = cycleCount(entry.rows)}
						<button
							type="button"
							class="pressable -ml-1 inline-flex items-center gap-2 rounded-full py-1 pl-1 pr-3 text-sm text-subtle hover:text-fg coarse:min-h-11"
							data-testid="cycles-folded"
							onclick={() => (openCycles = new Set([...openCycles, entry.key, ...entry.rows.map((r) => `cycles:${r.key}`)]))}
						>
							<Icon name="retry" size={13} class="shrink-0" />{n} earlier cycle{n === 1 ? '' : 's'} · show
						</button>
					{:else}
					{@const item = entry.row.it}
					{@const idx = entry.row.idx}
					{#if stamps.get(idx)}
						<p class="pt-1 text-center text-micro text-subtle" data-testid="time-stamp">{stamps.get(idx)}</p>
					{/if}
					{#if item.kind === 'task'}
						<div data-task-anchor={item.t.id}><TaskBlock taskId={item.t.id} cleared={clearedIds.has(item.t.id)} /></div>
					{:else if item.kind === 'failed'}
						<FailedRunsGroup tasks={item.tasks.filter((t) => !clearedIds.has(t.id))} />
					{:else}
					{@const m = item.m}
					{#if m.role === 'user'}
						<MessageBubble message={m} />
						{@const steer = steerNote(m, m.task_id ? live.tasks[m.task_id] : undefined, botName)}
						{#if steer}
							<p class="-mt-1 text-right text-micro text-subtle" data-testid="steer-note">
								{steer}
							</p>
						{/if}
						{#if m.task_id && firstUserOfTask.get(m.task_id) === m.id}
							<div data-task-anchor={m.task_id}><TaskBlock taskId={m.task_id} cleared={clearedIds.has(m.task_id)} /></div>
							<!-- no reply yet (still running, stopped or failed): show what was created so far -->
							{#if !repliedTasks.has(m.task_id) && (live.files[m.task_id]?.length ?? 0) > 0}
								<div class="space-y-2" data-testid="file-cards">
									{@render fileStack(live.files[m.task_id] ?? [])}
								</div>
							{/if}
						{/if}
					{:else if systemMetaOf(m)?.kind === 'bot'}
						<SystemTimelineLine message={m} />
					{:else if isCycleReply(m)}
						{#if lastReplyOfTask.get(m.task_id!) === m.id}
							<div data-task-anchor={m.task_id}><TaskBlock taskId={m.task_id!} cleared={clearedIds.has(m.task_id!)} /></div>
							{#if (live.files[m.task_id!]?.length ?? 0) > 0}
								<div class="space-y-2" data-testid="file-cards">{@render fileStack(live.files[m.task_id!] ?? [])}</div>
							{/if}
						{/if}
					{:else}
						<MessageBubble
							message={m}
							hideError={!!m.task_id && clearedIds.has(m.task_id)}
							canRetry={m.id === lastAssistantId && !running}
							onretry={retry}
							onquote={(q) => composer?.quote(q)}
						/>
						{#if m.task_id && lastReplyOfTask.get(m.task_id) === m.id && (live.files[m.task_id]?.length ?? 0) > 0}
							<div class="space-y-2" data-testid="file-cards">
								{@render fileStack(live.files[m.task_id] ?? [])}
							</div>
						{/if}
					{/if}
					{/if}
					{/if}
				{/each}
				<PlanLanes threadId={id} />
				{#if digest}
					<DigestCard {digest} limit={digestLimit} onopen={openTask} onreply={() => composer?.focus()} ondismiss={() => (digest = null)} />
				{/if}
			{/if}
			<div bind:this={bottom} class="h-px" aria-hidden="true"></div>
		</div>
	</div>
	{#if newBelow}
		<button
			type="button"
			class="pressable absolute bottom-3 left-1/2 z-sticky inline-flex h-9 -translate-x-1/2 items-center gap-1.5 rounded-full bg-bubble-user px-3.5 text-sm font-medium text-on-bubble-user shadow-pop coarse:h-11"
			data-testid="new-messages"
			onclick={jumpToNew}
		>
			<Icon name="arrow-down" size={14} /> New messages
		</button>
	{/if}
	</div>

	<FilesPanel
		open={filesOpen}
		threadId={id}
		loaded={loadedFiles}
		onclose={() => (filesOpen = false)}
		ondeleted={(fid) => (loadedFiles = loadedFiles.filter((f) => f.id !== fid))}
	/>

	<div class="shrink-0 px-5 pb-4 pt-2" style="padding-bottom: calc(1rem + env(safe-area-inset-bottom))">
		<div class="mx-auto w-full max-w-col">
			{#if waitingAgents.length && !(panelShown && (agentsFull || agentsSide || agentsSheet))}
				<div class="mb-2 space-y-1" role="status" data-testid="agents-needs-you">
					{#each waitingAgents.slice(0, 3) as a (a.task_id + '/' + a.id)}
						<div class="flex items-center gap-2 rounded-lg border border-border px-3 py-1.5 text-sm">
							<Dot state="waiting" size={7} />
							<span class="min-w-0 flex-1 truncate"><span class="text-fg">{a.name}</span> <span class="text-muted">needs you: {question(a)}</span></span>
							<button type="button" class="pressable shrink-0 rounded-md px-2 py-0.5 coarse:min-h-11 coarse:min-w-11 text-sm text-accent hover:bg-hover" onclick={() => agentsPanel.show(a.task_id, a.id)}>Open</button>
						</div>
					{/each}
					{#if waitingAgents.length > 3}<p class="px-1 text-xs text-subtle">and {waitingAgents.length - 3} more</p>{/if}
				</div>
			{/if}
			<Composer
				bind:this={composer}
				projectLocked
				projectId={thread?.project_id ?? null}
				threadId={id}
				{threadNodeId}
				{running}
				onsend={send}
				onstop={stop}
				placeholder={running ? `Add a message — ${botName} will pick it up` : `Message ${botName}`}
			/>
		</div>
	</div>
	{/if}
</div>
	{#if previewOpen && preview.file && !agentsFull}
		<PreviewPanel file={preview.file} onclose={() => preview.close()} />
	{/if}
	{#if rightShown}
		<RightPanel
			tabs={panelTabs}
			bind:active={panelTab}
			open={true}
			title={bot ? bot.name : 'Side panel'}
			onclose={closePanel}
			wide={panelTab === 'helpers' && !!panelTaskId}
			back={drilled && drilled === panelTab ? { label: 'Overview', onback: backToOverview } : undefined}
			onsettings={panelTab === 'overview' ? () => drillTo('settings') : undefined}
		>
			{#snippet children(tab: string)}
				{#if tab === 'overview'}
					{#if bot}
						<OverviewTab
							{bot}
							{runsOn}
							helpers={agentTasks[0] ? agents.list(agentTasks[0], 'active') : []}
							helperTotal={agentTotal}
							files={loadedFiles}
							{fileCount}
							ondrill={drillTo}
						/>
					{:else}
						<PanelEmpty icon="users" line="Nothing to show yet." />
					{/if}
				{:else if tab === 'threads'}
					{#if bot}<ThreadsTab {bot} threadId={id} onnavigate={() => (desktop ? null : shellPanel.close())} />{/if}
				{:else if tab === 'helpers'}
					{#if panelTaskId}
						<div class="flex h-full min-h-0 flex-col" role="region" aria-label="Agents" data-testid="agents-side">
							<AgentsPanel taskId={panelTaskId} layout="side" onclose={closePanel} />
						</div>
					{:else}
						<PanelEmpty icon="users" line="No helpers in this chat." hint="When {botName} splits a task into parallel work, each helper shows here." />
					{/if}
				{:else if tab === 'files'}
					<FilesPanel
						inline
						open={true}
						threadId={id}
						loaded={loadedFiles}
						onclose={() => {}}
						ondeleted={(fid) => (loadedFiles = loadedFiles.filter((f) => f.id !== fid))}
					/>
				{:else if tab === 'routines'}
					{#if bot}<RoutinesTab {bot} initialOpen={drilled === 'routines' ? drillOpen : undefined} />{/if}
				{:else if tab === 'board'}
					{#if bot}{#key bot.id}<BoardTab boardId={bot.id} fullHref={`${botHref(bot)}/board`} />{/key}{/if}
				{:else if tab === 'log'}
					{#if bot}{#key bot.id}<WorkLogTab botId={bot.id} />{/key}{/if}
				{:else if tab === 'settings'}
					{#if bot}{#key bot.id}<BotSettingsPanel {bot} />{/key}{:else}<PanelEmpty icon="sliders" line="Bot settings need a newer hub." />{/if}
				{:else if tab === 'live'}
					{#if liveTaskId}
						<div class="h-full min-h-0" data-testid="live-side">
							{#key liveTaskId}<AgentLiveView taskId={liveTaskId} embedded fullHref={bot ? liveRoute(bot.id, liveTaskId) : ''} />{/key}
						</div>
					{/if}
				{/if}
			{/snippet}
		</RightPanel>
	{/if}
</div>

{#if agentsSheet && panelTaskId}
	<div class="fixed inset-0 z-modal flex flex-col justify-end" data-testid="agents-sheet">
		<button type="button" class="absolute inset-0 bg-overlay" aria-label="Close the agents panel" tabindex="-1" onclick={closeAgents}></button>
		<div class="relative flex max-h-[85dvh] min-h-[50dvh] flex-col overflow-hidden rounded-t-xl border-t border-border bg-bg shadow-pop">
			<AgentsPanel taskId={panelTaskId} layout="sheet" onclose={closeAgents} />
		</div>
	</div>
{/if}

{#if agentsFull && panelTaskId}
	<div class="fixed inset-0 z-modal flex flex-col bg-bg" data-testid="agents-full">
		<AgentsPanel taskId={panelTaskId} layout="full" onclose={closeAgents} />
	</div>
{/if}
