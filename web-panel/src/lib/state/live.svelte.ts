// Live agent state, folded from the sync event stream (and from the Dexie replay
// on startup). Components read these reactive maps directly.
import type {
	ApprovalChoice,
	ApprovalPayload,
	ClarifyPayload,
	PrivilegedAction,
	Reaction,
	DeltaPayload,
	MessageReadPayload,
	ReactionPayload,
	FileInfo,
	FilePayload,
	Message,
	NodeStatusPayload,
	SecretAckPayload,
	StepPayload,
	StepOutputPayload,
	SubagentPayload,
	SynusNode,
	TaskDismissedPayload,
	Task
} from '$lib/api/types';
import { ms } from '$lib/util/time';
import type { ConnectionStatus, StoredEvent } from '$lib/sync/types';
import { agents } from './agents.svelte';
import { helpers } from './helpers.svelte';
import { missions, threadSettings } from './missions.svelte';
import { routinesLive } from './routines.svelte';
import { board } from './board.svelte';
import { unread } from './unread.svelte';

export interface StepRow {
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	/** the tool's arguments */
	detail?: string;
	/** preview of the tool's output, when the source sends it */
	result?: string;
	/** live output while the step runs (step_output events, newest LIVE_OUTPUT_MAX chars); dropped when it ends */
	live?: string;
	elapsed_ms: number;
}

/** how much live output one running step keeps (the newest part) */
export const LIVE_OUTPUT_MAX = 64 * 1024;

/** append a live output delta to what a running step has shown so far, keeping the newest LIVE_OUTPUT_MAX chars */
export function appendLiveOutput(prev: string | undefined, text: string): string {
	const next = (prev ?? '') + text;
	if (next.length <= LIVE_OUTPUT_MAX) return next;
	const cut = next.slice(-LIVE_OUTPUT_MAX);
	const nl = cut.indexOf('\n');
	return nl >= 0 && nl < 1024 ? cut.slice(nl + 1) : cut;
}

export interface SubagentRow {
	id: string;
	goal: string;
	state: string;
	text: string;
}
export interface ApprovalRow {
	approval_id: string;
	summary: string;
	command?: string;
	/** connector side-effect tool (gmail_send ...) and its arguments */
	tool?: string;
	args?: Record<string, unknown>;
	/** "approval" (default), "privileged" (root helper action) or "clarify" (the agent asks a question) */
	kind?: 'approval' | 'privileged' | 'clarify';
	/** what the user may pick; absent = once and deny */
	choices?: ApprovalChoice[];
	/** clarify: suggested answers */
	options?: string[];
	/** clarify: ask for a vault login (form card) for this website */
	form?: 'vault_login';
	origin?: string;
	suggested_label?: string;
	privileged?: PrivilegedAction;
	/** what the user decided: the choice taken, or the reply to a clarify question */
	answer?: string;
	/** queued by a cron job rather than a live chat */
	source?: 'chat' | 'schedule';
	/** the subagent that asked (agent panel); absent = the task's root agent */
	agent_id?: string;
	status: 'pending' | 'approved' | 'denied' | 'closed';
}
export interface NodeProgress {
	phase?: string;
	log: string[];
}

const isOpen = (s: string) => s === 'queued' || s === 'running' || s === 'waiting';

export interface LiveHooks {
	node?: (n: SynusNode | string) => void;
	secretAck?: (a: SecretAckPayload) => void;
	unknownThread?: (threadId: string) => void;
	threadTouched?: (threadId: string, at: number) => void;
	/** a chat message arrived (live or replayed): the bot sidebar keeps its preview line */
	message?: (m: Message) => void;
	/** bot_update / bot_folder_update / thread_rollover (docs/SYNUS-API.md "Live sync") */
	bot?: (kind: 'bot_update' | 'bot_folder_update' | 'thread_rollover', payload: unknown) => void;
}

class Live {
	tasks = $state<Record<string, Task>>({});
	steps = $state<Record<string, StepRow[]>>({});
	subagents = $state<Record<string, SubagentRow[]>>({});
	approvals = $state<Record<string, ApprovalRow[]>>({});
	messages = $state<Record<string, Message[]>>({});
	/** files the agent created, by task id */
	files = $state<Record<string, FileInfo[]>>({});
	progress = $state<Record<string, NodeProgress>>({});
	/** transient reasoning trace per live message id (channel:"thinking" deltas); never persisted */
	thinking = $state<Record<string, string>>({});
	acks = $state<Record<string, Record<string, { ok: boolean; error?: string }>>>({});
	status = $state<ConnectionStatus>('idle');
	/** the replay after sign-in reached the hub's head: an empty list now really means empty */
	caughtUp = $state(false);
	hooks: LiveHooks = {};

	reset() {
		this.tasks = {};
		this.steps = {};
		this.subagents = {};
		this.approvals = {};
		this.messages = {};
		this.files = {};
		this.progress = {};
		this.thinking = {};
		this.acks = {};
		this.status = 'idle';
		this.caughtUp = false;
		agents.reset();
		helpers.reset();
		missions.reset();
		board.reset();
		threadSettings.reset();
		unread.reset();
	}

	setTasks(list: Task[]) {
		const next: Record<string, Task> = { ...this.tasks };
		// Live events (already applied) are newer than this REST snapshot; don't clobber them.
		const ended: Task[] = [];
		for (const t of list) {
			const cur = next[t.id];
			if (!cur || (isOpen(cur.status) && !isOpen(t.status))) {
				next[t.id] = t;
				if (!isOpen(t.status)) ended.push(t);
			}
		}
		this.tasks = next;
		for (const t of ended) this.endStreaming(t.thread_id, t.id);
	}

	/**
	 * A task ended: none of its replies is still streaming (no stuck cursor; Copy and Retry show).
	 * Replies are linked to their task by task_id; one without a link is cleared too.
	 */
	private endStreaming(threadId: string, taskId: string) {
		const list = threadId ? this.messages[threadId] : undefined;
		if (!list) return;
		const mine = (m: Message) => m.role === 'assistant' && (m.task_id === taskId || !m.task_id);
		// a reply of this task that never got any text (still streaming, or finished empty) is dropped
		const empty = (m: Message) => mine(m) && !m.content.trim() && (m.streaming || m.task_id === taskId);
		if (!list.some((m) => mine(m) && (m.streaming || empty(m)))) return;
		for (const m of list) if (empty(m)) this.clearThinking(m.id);
		this.messages[threadId] = list
			.filter((m) => !empty(m))
			.map((m) => (m.streaming && mine(m) ? { ...m, streaming: false } : m));
	}

	private clearThinking(messageId: string) {
		if (!(messageId in this.thinking)) return;
		const next = { ...this.thinking };
		delete next[messageId];
		this.thinking = next;
	}

	/** A live reply is still being written (its task runs, or we can't tell and the hub has less). */
	private stillStreaming(live: Message, rest: Message): boolean {
		if (!live.streaming) return false;
		const t = live.task_id ? this.tasks[live.task_id] : undefined;
		if (t) return isOpen(t.status);
		return live.content.length > rest.content.length;
	}

	/**
	 * Merge REST-loaded messages into the live map (by id). Live content wins while it is really
	 * still streaming; a stale one (its task ended, e.g. a dropped stream) takes the hub's copy.
	 */
	mergeMessages(threadId: string, list: Message[]) {
		const cur = new Map((this.messages[threadId] ?? []).map((m) => [m.id, m]));
		for (const m of list) {
			const existing = cur.get(m.id);
			if (existing && this.stillStreaming(existing, m)) continue;
			cur.set(m.id, { ...m, streaming: false });
		}
		this.messages[threadId] = [...cur.values()].sort((a, b) => ms(a.created_at) - ms(b.created_at));
	}

	upsertMessage(m: Message) {
		this.mergeMessages(m.thread_id, [m]);
	}

	/** files loaded from the REST list that the agent created (so cards survive pruned history) */
	mergeFiles(list: FileInfo[]) {
		for (const f of list) {
			if (!f.task_id) continue;
			const cur = this.files[f.task_id] ?? [];
			if (!cur.some((x) => x.id === f.id)) this.files[f.task_id] = [...cur, f];
		}
	}

	removeFile(fileId: string) {
		for (const k of Object.keys(this.files)) {
			const list = this.files[k] ?? [];
			if (list.some((f) => f.id === fileId)) this.files[k] = list.filter((f) => f.id !== fileId);
		}
	}

	/** every file the agent created in one chat, newest last */
	filesOfThread(threadId: string): FileInfo[] {
		const out: FileInfo[] = [];
		for (const list of Object.values(this.files))
			for (const f of list) if (f.thread_id === threadId) out.push(f);
		return out.sort((a, b) => ms(a.created_at) - ms(b.created_at));
	}

	removeThread(threadId: string) {
		delete this.messages[threadId];
	}

	markApproval(taskId: string, approvalId: string, status: ApprovalRow['status'], extra: Partial<Pick<ApprovalRow, 'answer'>> = {}) {
		const list = this.approvals[taskId];
		if (!list) return;
		this.approvals[taskId] = list.map((a) => (a.approval_id === approvalId ? { ...a, status, ...extra } : a));
	}

	pendingApprovals(taskId: string): ApprovalRow[] {
		return (this.approvals[taskId] ?? []).filter((a) => a.status === 'pending');
	}

	/** A new install run starts on this server (retry/repair): forget the previous run's phase and log. */
	resetProgress(nodeId: string) {
		if (!this.progress[nodeId]) return;
		const next = { ...this.progress };
		delete next[nodeId];
		this.progress = next;
	}

	applyEvents(evs: StoredEvent[]) {
		for (const ev of evs) this.apply(ev);
	}

	private threadOf(ev: StoredEvent, taskId?: string): string {
		return ev.threadId || (taskId ? (this.tasks[taskId]?.thread_id ?? '') : '');
	}

	apply(ev: StoredEvent) {
		unread.note(ev);
		switch (ev.kind) {
			case 'mission_updated': {
				missions.apply(ev);
				break;
			}
			case 'routine_updated':
			case 'routine_deleted':
			case 'routine_run': {
				routinesLive.apply(ev);
				break;
			}
			case 'board_item':
			case 'board_item_deleted': {
				board.apply(ev.kind, ev.payload);
				break;
			}
			case 'message': {
				const m = ev.payload as Message;
				if (!m?.id) return;
				const threadId = m.thread_id || ev.threadId;
				const known = this.messages[threadId];
				this.messages[threadId] = this.replaceMessage(known ?? [], {
					...m,
					thread_id: threadId,
					streaming: false
				});
				this.hooks.threadTouched?.(threadId, ev.createdAt);
				this.hooks.message?.({ ...m, thread_id: threadId });
				if (!known) this.hooks.unknownThread?.(threadId);
				break;
			}
			case 'bot_update':
			case 'bot_folder_update':
			case 'thread_rollover': {
				this.hooks.bot?.(ev.kind, ev.payload);
				break;
			}
			case 'message_reaction': {
				const p = ev.payload as ReactionPayload;
				if (p?.thread_id && p.message_id) this.setReactions(p.thread_id, p.message_id, p.reactions ?? []);
				break;
			}
			case 'task_dismissed': {
				const p = ev.payload as TaskDismissedPayload;
				if (Array.isArray(p?.task_ids)) helpers.markDismissed(p.task_ids);
				break;
			}
			case 'message_read': {
				const p = ev.payload as MessageReadPayload;
				const threadId = p?.thread_id || this.threadOf(ev, p?.task_id);
				if (!threadId || !p?.read_at || !p.message_ids?.length) return;
				this.markRead(threadId, p.message_ids, p.read_at);
				break;
			}
			case 'delta': {
				const p = ev.payload as DeltaPayload;
				const threadId = this.threadOf(ev, p.task_id);
				if (!threadId || !p.message_id) return;
				const list = this.messages[threadId] ?? [];
				const cur = list.find((m) => m.id === p.message_id);
				const isThinking = p.channel === 'thinking';
				const text = p.text ?? '';
				// reset: the hub retries this turn, so the partial text and reasoning so far are dropped
				if (p.reset) this.clearThinking(p.message_id);
				// nothing to show, or a replayed delta of a task that already ended: no empty bubble
				const owner = p.task_id ? this.tasks[p.task_id] : undefined;
				if (!cur && (!text || (isThinking && owner && !isOpen(owner.status)))) return;
				if (isThinking) {
					if (cur && !cur.streaming) return; // a persisted reply has no live trace
					this.thinking[p.message_id] = (this.thinking[p.message_id] ?? '') + text;
					if (cur) return;
				} else if (p.reset && cur?.streaming && !text && !this.thinking[p.message_id]) {
					// an unpersisted placeholder with nothing left: drop it
					this.messages[threadId] = list.filter((m) => m.id !== cur.id);
					break;
				}
				const next: Message = cur
					? { ...cur, content: p.reset ? text : cur.content + text, streaming: true }
					: {
							id: p.message_id,
							thread_id: threadId,
							role: 'assistant',
							content: isThinking ? '' : text,
							task_id: p.task_id,
							created_at: ev.createdAt,
							streaming: true
						};
				this.messages[threadId] = this.replaceMessage(list, next);
				break;
			}
			case 'step': {
				const p = ev.payload as StepPayload;
				const row: StepRow = {
					step_id: p.step_id,
					title: p.title,
					state: p.state,
					elapsed_ms: p.elapsed_ms ?? 0,
					...(p.tool ? { tool: p.tool } : {}),
					...(p.detail ? { detail: p.detail } : {}),
					...(p.result ? { result: p.result } : {})
				};
				const list = this.steps[p.task_id] ?? [];
				const i = list.findIndex((s) => s.step_id === p.step_id);
				const merge = (s: StepRow): StepRow => {
					const next: StepRow = { ...s, ...row };
					// the step ended: its final output replaces the live text
					if (row.state !== 'running') delete next.live;
					return next;
				};
				this.steps[p.task_id] = i >= 0 ? list.map((s, j) => (j === i ? merge(s) : s)) : [...list, row];
				break;
			}
			case 'step_output': {
				// live command output: only onto a step that is still running (a late chunk never
				// overwrites a finished step's final output)
				const p = ev.payload as StepOutputPayload;
				if (!p?.task_id || !p.step_id || !p.text) return;
				const list = this.steps[p.task_id];
				const i = list ? list.findIndex((s) => s.step_id === p.step_id) : -1;
				if (!list || i < 0 || list[i]!.state !== 'running') return;
				this.steps[p.task_id] = list.map((s, j) => (j === i ? { ...s, live: appendLiveOutput(s.live, p.text) } : s));
				break;
			}
			case 'subagent_delta': {
				const p = ev.payload as SubagentPayload;
				const list = this.subagents[p.task_id] ?? [];
				const i = list.findIndex((s) => s.id === p.subagent_id);
				const prev = i >= 0 ? list[i] : undefined;
				const row: SubagentRow = {
					id: p.subagent_id,
					goal: p.goal || prev?.goal || '',
					state: p.state,
					text: (prev?.text ?? '') + (p.text ?? '')
				};
				this.subagents[p.task_id] =
					i >= 0 ? list.map((s, j) => (j === i ? row : s)) : [...list, row];
				agents.apply(ev);
				break;
			}
			case 'agent_spawned':
			case 'agent_updated':
			case 'agent_step':
			case 'agent_message':
			case 'agent_finished': {
				agents.apply(ev);
				break;
			}
			case 'approval_request': {
				const p = ev.payload as ApprovalPayload;
				const list = this.approvals[p.task_id] ?? [];
				if (list.some((a) => a.approval_id === p.approval_id)) return;
				this.approvals[p.task_id] = [
					...list,
					{
						approval_id: p.approval_id,
						summary: p.summary,
						status: 'pending',
						...(p.command ? { command: p.command } : {}),
						...(p.tool ? { tool: p.tool } : {}),
						...(p.args && typeof p.args === 'object' ? { args: p.args } : {}),
						...(p.kind === 'privileged' ? { kind: 'privileged' as const } : {}),
						...(p.choices?.length ? { choices: p.choices } : {}),
						...(p.privileged ? { privileged: p.privileged } : {}),
						...(p.source ? { source: p.source } : {}),
						...(p.agent_id ? { agent_id: p.agent_id } : {})
					}
				];
				break;
			}
			case 'clarify_request': {
				const p = ev.payload as ClarifyPayload;
				if (!p?.task_id || !p.clarify_id) return;
				const list = this.approvals[p.task_id] ?? [];
				if (list.some((a) => a.approval_id === p.clarify_id)) return;
				this.approvals[p.task_id] = [
					...list,
					{
						approval_id: p.clarify_id,
						summary: p.question,
						status: 'pending',
						kind: 'clarify',
						...(p.choices?.length ? { options: p.choices } : {}),
						...(p.agent_id ? { agent_id: p.agent_id } : {}),
						...(p.form === 'vault_login' && p.origin ? { form: p.form, origin: p.origin, ...(p.suggested_label ? { suggested_label: p.suggested_label } : {}) } : {})
					}
				];
				break;
			}
			case 'task_update': {
				const t = ev.payload as Task;
				if (!t?.id) return;
				const before = this.tasks[t.id];
				this.tasks[t.id] = t;
				// a task that ends while we watch live (not a replay) is news for its chat
				const threadOfTask = t.thread_id || ev.threadId;
				if (this.status === 'open' && threadOfTask && !isOpen(t.status) && (!before || isOpen(before.status)) && !t.parent_task_id)
					unread.finished(threadOfTask);
				if (!isOpen(t.status)) this.endStreaming(t.thread_id || ev.threadId, t.id);
				if (t.status !== 'waiting' && this.approvals[t.id]) {
					this.approvals[t.id] = (this.approvals[t.id] ?? []).map((a) =>
						a.status === 'pending' ? { ...a, status: 'closed' } : a
					);
				}
				if (t.thread_id) this.hooks.threadTouched?.(t.thread_id, ev.createdAt);
				break;
			}
			case 'node_status': {
				const p = ev.payload as NodeStatusPayload;
				const id = typeof p.node === 'string' ? p.node : p.node?.id;
				if (id && (p.phase || p.log_line)) {
					// a run that starts over at "connecting" (retry/repair, also on replay) starts a new log
					const prev = this.progress[id];
					const restart = p.phase === 'connecting' && !!prev?.phase && prev.phase !== 'connecting';
					const cur = !prev || restart ? { log: [] } : prev;
					this.progress[id] = {
						phase: p.phase ?? cur.phase,
						log: p.log_line ? [...cur.log, p.log_line].slice(-80) : cur.log
					};
				}
				this.hooks.node?.(p.node);
				break;
			}
			case 'file': {
				const p = ev.payload as FilePayload;
				const f = p?.file;
				if (!f?.id) return;
				const taskId = p.task_id || f.task_id || '';
				const threadId = f.thread_id || ev.threadId || (taskId ? this.tasks[taskId]?.thread_id : '') || '';
				const file: FileInfo = { ...f, ...(threadId ? { thread_id: threadId } : {}), ...(taskId ? { task_id: taskId } : {}) };
				const list = this.files[taskId] ?? [];
				this.files[taskId] = list.some((x) => x.id === file.id)
					? list.map((x) => (x.id === file.id ? file : x))
					: [...list, file];
				// a helper's file (agent_id): its row in the agent panel gets the file_id
				if (p.agent_id && taskId) agents.apply(ev);
				break;
			}
			case 'secret_ack': {
				const p = ev.payload as SecretAckPayload;
				const cur = this.acks[p.secret_id] ?? {};
				this.acks[p.secret_id] = {
					...cur,
					[p.node_id]: { ok: p.ok, ...(p.error ? { error: p.error } : {}) }
				};
				this.hooks.secretAck?.(p);
				break;
			}
		}
	}

	/** a running agent read these messages mid-run */
	/** replace one message's reactions (a message_reaction event or the answer of a toggle) */
	setReactions(threadId: string, messageId: string, reactions: Reaction[]) {
		const list = this.messages[threadId];
		if (!list) return;
		this.messages[threadId] = list.map((m) => (m.id === messageId ? { ...m, reactions } : m));
	}

	markRead(threadId: string, ids: string[], readAt: string | number) {
		const list = this.messages[threadId];
		if (!list) return;
		const set = new Set(ids);
		this.messages[threadId] = list.map((m) => (set.has(m.id) ? { ...m, read_at: readAt } : m));
	}

	private replaceMessage(list: Message[], m: Message): Message[] {
		const i = list.findIndex((x) => x.id === m.id);
		const next = i >= 0 ? list.map((x, j) => (j === i ? { ...x, ...m } : x)) : [...list, m];
		return next.sort((a, b) => ms(a.created_at) - ms(b.created_at));
	}
}

export const live = new Live();
