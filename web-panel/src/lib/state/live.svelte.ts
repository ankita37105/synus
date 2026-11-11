// Live agent state, folded from the sync event stream (and from the Dexie replay
// on startup). Components read these reactive maps directly.
import type {
	ApprovalPayload,
	DeltaPayload,
	FileInfo,
	FilePayload,
	Message,
	NodeStatusPayload,
	SecretAckPayload,
	StepPayload,
	SubagentPayload,
	SynusNode,
	Task
} from '$lib/api/types';
import { ms } from '$lib/util/time';
import type { ConnectionStatus, StoredEvent } from '$lib/sync/types';

export interface StepRow {
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	detail?: string;
	elapsed_ms: number;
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
	status: 'pending' | 'approved' | 'denied' | 'closed';
}
export interface NodeProgress {
	phase?: string;
	log: string[];
}

export interface LiveHooks {
	node?: (n: SynusNode | string) => void;
	secretAck?: (a: SecretAckPayload) => void;
	unknownThread?: (threadId: string) => void;
	threadTouched?: (threadId: string, at: number) => void;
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
	acks = $state<Record<string, Record<string, { ok: boolean; error?: string }>>>({});
	status = $state<ConnectionStatus>('idle');
	hooks: LiveHooks = {};

	reset() {
		this.tasks = {};
		this.steps = {};
		this.subagents = {};
		this.approvals = {};
		this.messages = {};
		this.files = {};
		this.progress = {};
		this.acks = {};
		this.status = 'idle';
	}

	setTasks(list: Task[]) {
		const next: Record<string, Task> = { ...this.tasks };
		// Live events (already applied) are newer than this REST snapshot; don't clobber them.
		const open = (s: string) => s === 'queued' || s === 'running' || s === 'waiting';
		for (const t of list) {
			const cur = next[t.id];
			if (!cur || (open(cur.status) && !open(t.status))) next[t.id] = t;
		}
		this.tasks = next;
	}

	/** Merge REST-loaded messages into the live map (by id; live content wins while streaming). */
	mergeMessages(threadId: string, list: Message[]) {
		const cur = new Map((this.messages[threadId] ?? []).map((m) => [m.id, m]));
		for (const m of list) {
			const existing = cur.get(m.id);
			if (existing?.streaming) continue;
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

	markApproval(taskId: string, approvalId: string, status: ApprovalRow['status']) {
		const list = this.approvals[taskId];
		if (!list) return;
		this.approvals[taskId] = list.map((a) => (a.approval_id === approvalId ? { ...a, status } : a));
	}

	pendingApprovals(taskId: string): ApprovalRow[] {
		return (this.approvals[taskId] ?? []).filter((a) => a.status === 'pending');
	}

	applyEvents(evs: StoredEvent[]) {
		for (const ev of evs) this.apply(ev);
	}

	private threadOf(ev: StoredEvent, taskId?: string): string {
		return ev.threadId || (taskId ? (this.tasks[taskId]?.thread_id ?? '') : '');
	}

	apply(ev: StoredEvent) {
		switch (ev.kind) {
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
				if (!known) this.hooks.unknownThread?.(threadId);
				break;
			}
			case 'delta': {
				const p = ev.payload as DeltaPayload;
				const threadId = this.threadOf(ev, p.task_id);
				if (!threadId || !p.message_id) return;
				const list = this.messages[threadId] ?? [];
				const cur = list.find((m) => m.id === p.message_id);
				const next: Message = cur
					? { ...cur, content: cur.content + p.text, streaming: true }
					: {
							id: p.message_id,
							thread_id: threadId,
							role: 'assistant',
							content: p.text,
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
					...(p.detail ? { detail: p.detail } : {})
				};
				const list = this.steps[p.task_id] ?? [];
				const i = list.findIndex((s) => s.step_id === p.step_id);
				this.steps[p.task_id] =
					i >= 0 ? list.map((s, j) => (j === i ? { ...s, ...row } : s)) : [...list, row];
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
						...(p.args && typeof p.args === 'object' ? { args: p.args } : {})
					}
				];
				break;
			}
			case 'task_update': {
				const t = ev.payload as Task;
				if (!t?.id) return;
				this.tasks[t.id] = t;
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
					const cur = this.progress[id] ?? { log: [] };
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

	private replaceMessage(list: Message[], m: Message): Message[] {
		const i = list.findIndex((x) => x.id === m.id);
		const next = i >= 0 ? list.map((x, j) => (j === i ? { ...x, ...m } : x)) : [...list, m];
		return next.sort((a, b) => ms(a.created_at) - ms(b.created_at));
	}
}

export const live = new Live();
