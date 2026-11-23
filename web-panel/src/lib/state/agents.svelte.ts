// Agent panel state: the subagents of each task, folded from the sync stream (agent_* events and
// the legacy subagent_delta) and from GET /api/tasks/{id}/agents. Contract:
// docs/agent-panel-contract.md sections 1, 2 and 7. WEB-UI and INTEGRATION import only `agents`
// and `agentsPanel` from here; nothing else in the UI calls the agents endpoints directly.
import { api, ApiError } from '$lib/api';
import type {
	AgentAction,
	AgentFile,
	AgentFinishedPayload,
	AgentLogLine,
	AgentMessagePayload,
	AgentsSummary,
	AgentSpawnedPayload,
	AgentStatus,
	AgentStep,
	AgentStepPayload,
	AgentUpdatedPayload,
	ApprovalChoice,
	FilePayload,
	RetryAgentBody,
	SpawnAgentBody,
	SubAgent,
	SubagentPayload,
	Task
} from '$lib/api/types';
import type { StoredEvent } from '$lib/sync/types';
import { ms } from '$lib/util/time';
import { live, type ApprovalRow } from './live.svelte';
import { toast } from './toast.svelte';

export type AgentFilter = 'all' | 'active' | 'needs_you' | 'done' | 'failed';

/** client-side caps (contract section 7) */
export const MAX_STEPS = 200;
export const MAX_OUTPUT = 64 * 1024;
export const MAX_LOG = 500;
/** an agent text log line grows by coalescing streamed chunks up to this size */
const LOG_LINE_MAX = 4096;
const MAX_TEXT_BYTES = 16384;
const MAX_GOAL = 8000;
const ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

const FINAL: AgentStatus[] = ['done', 'failed', 'stopped'];
const ACTIVE: AgentStatus[] = ['queued', 'running', 'waiting', 'paused'];
export const isFinalAgent = (s: AgentStatus) => FINAL.includes(s);
const taskOpen = (t: Task | undefined) => !t || t.status === 'queued' || t.status === 'running' || t.status === 'waiting';

const key = (taskId: string, agentId: string) => `${taskId}/${agentId}`;
const runes = (s: string) => [...s].length;
const bytes = (s: string) => new TextEncoder().encode(s).length;

/** the `can` rules of contract 1.2 (LINK computes them for hermes rows; we use them as a fallback) */
export function canFor(status: AgentStatus, kind: SubAgent['kind'], taskIsOpen: boolean, acceptingMessages = true): AgentAction[] {
	if (kind === 'task') return isFinalAgent(status) ? [] : ['stop'];
	if (status === 'paused') return ['resume', 'stop', 'message'];
	if (isFinalAgent(status)) return taskIsOpen ? ['retry'] : [];
	return acceptingMessages ? ['message', 'pause', 'stop'] : ['pause', 'stop'];
}

function blank(taskId: string, id: string, n: number): SubAgent {
	return {
		id,
		task_id: taskId,
		parent_id: null,
		kind: 'hermes',
		name: `Agent ${n}`,
		role: '',
		goal: '',
		status: 'running',
		current_step: '',
		steps: [],
		started_at: null,
		ended_at: null,
		tokens_in: 0,
		tokens_out: 0,
		model: '',
		summary: '',
		output: '',
		files: [],
		pending_approval: null,
		retry_of: null,
		attempt: 1,
		user_spawned: false,
		can: []
	};
}

/** fill the fields a sloppy or partial source may have left out */
function normalize(a: Partial<SubAgent> & { id: string }, taskId: string, n: number): SubAgent {
	const b = blank(taskId, a.id, n);
	const out = { ...b, ...a, task_id: taskId } as SubAgent;
	out.steps = Array.isArray(a.steps) ? a.steps.slice(-MAX_STEPS) : [];
	out.files = Array.isArray(a.files) ? a.files : [];
	out.can = Array.isArray(a.can) ? a.can : b.can;
	out.output = clipOutput(typeof a.output === 'string' ? a.output : '');
	if (!a.name) out.name = b.name;
	return out;
}

function clipOutput(s: string): string {
	return s.length > MAX_OUTPUT ? s.slice(s.length - MAX_OUTPUT) : s;
}

function mergeFiles(cur: AgentFile[], add: AgentFile[] | undefined): AgentFile[] {
	if (!add?.length) return cur;
	const out = [...cur];
	for (const f of add) {
		if (!f?.path) continue;
		const i = out.findIndex((x) => x.path === f.path);
		if (i < 0) out.push(f);
		// "written" wins over "read"; a file_id, once known, is kept
		else out[i] = { ...out[i], ...f, action: out[i]!.action === 'written' || f.action === 'written' ? 'written' : 'read', ...((f.file_id ?? out[i]!.file_id) ? { file_id: f.file_id ?? out[i]!.file_id } : {}) };
	}
	return out;
}

function upsertStep(list: AgentStep[], s: AgentStep): AgentStep[] {
	// a step update is almost always for the newest step: search from the end
	let i = -1;
	for (let j = list.length - 1; j >= 0; j--) {
		if (list[j]!.step_id === s.step_id) {
			i = j;
			break;
		}
	}
	const start = i < 0 && list.length >= MAX_STEPS ? list.length - MAX_STEPS + 1 : 0;
	const next = list.slice(start);
	if (i >= 0) next[i - start] = { ...list[i]!, ...s };
	else next.push(s);
	return next;
}

const TASK_STATUS: Record<Task['status'], AgentStatus> = {
	queued: 'queued',
	running: 'running',
	waiting: 'waiting',
	done: 'done',
	failed: 'failed',
	stopped: 'stopped'
};

/** a delegated child task (task.parent_task_id) shown as a read-mostly agent row */
function taskRow(child: Task, parentId: string): SubAgent {
	const status = TASK_STATUS[child.status] ?? 'running';
	const steps: AgentStep[] = (live.steps[child.id] ?? []).map((s) => ({
		step_id: s.step_id,
		title: s.title,
		state: s.state,
		...(s.tool ? { tool: s.tool } : {}),
		...(s.detail ? { detail: s.detail } : {}),
		...(s.result ? { result: s.result } : {}),
		started_at: 0,
		elapsed_ms: s.elapsed_ms
	}));
	const running = [...steps].reverse().find((s) => s.state === 'running');
	const pending = live.pendingApprovals(child.id)[0];
	return {
		id: child.id,
		task_id: parentId,
		parent_id: null,
		kind: 'task',
		name: child.title || 'Delegated task',
		role: '',
		goal: child.title,
		status,
		current_step: running?.title ?? '',
		steps: steps.slice(-MAX_STEPS),
		started_at: ms(child.started_at) || null,
		ended_at: ms(child.finished_at) || null,
		tokens_in: 0,
		tokens_out: 0,
		model: child.model,
		summary: '',
		output: '',
		files: (live.files[child.id] ?? []).map((f) => ({ path: f.name, action: 'written' as const, file_id: f.id })),
		pending_approval: pending?.approval_id ?? null,
		...(child.error ? { error: child.error } : {}),
		retry_of: null,
		attempt: 1,
		user_spawned: false,
		can: canFor(status, 'task', true)
	};
}

const DEFAULT_NAME = /^Agent \d+$/;

/**
 * Number the default helper names ("Agent N", per task from 1) sequentially across the task lists
 * of one chat, given oldest task first. Custom names are left alone; rows are copied only when the
 * name changes, and the first task keeps its numbers.
 */
export function renumberAgents(lists: SubAgent[][]): SubAgent[][] {
	let n = 0;
	return lists.map((list) =>
		list.map((a) => {
			if (a.kind !== 'hermes' || !DEFAULT_NAME.test(a.name)) return a;
			n++;
			const name = `Agent ${n}`;
			return name === a.name ? a : { ...a, name };
		})
	);
}

class AgentsState {
	/** hermes rows (events + GET), task_id -> agents in spawn order */
	rows = $state<Record<string, SubAgent[]>>({});
	/** "taskId/agentId" -> log lines (agent output paragraphs, user messages, Synus notes) */
	logs = $state<Record<string, AgentLogLine[]>>({});
	/** task_id -> thread_id as seen on the agents' events (for tasksWithAgents before the task loads) */
	threads = $state<Record<string, string>>({});
	/** task_id -> pause-all in force */
	allPaused = $state<Record<string, boolean>>({});
	/** "taskId/agentId" or "taskId/*" -> action in flight (button spinners) */
	busy = $state<Record<string, string>>({});
	/** task_id -> false when GET said supported:false */
	supported = $state<Record<string, boolean>>({});
	/** "taskId/agentId" -> tasks started by messaging that helper after it finished (oldest first) */
	followups = $state<Record<string, string[]>>({});
	/** agents seen through agent_* events or GET: their legacy subagent_delta is ignored */
	private typed = new Set<string>();
	/** "taskId/agentId" -> index in rows[taskId] (rows only ever append, so an index never moves) */
	private idx = new Map<string, number>();

	/** task_id -> agents in spawn order (includes kind:'task' rows derived from live.tasks) */
	byTask = $derived.by(() => {
		const out: Record<string, SubAgent[]> = {};
		for (const [taskId, list] of Object.entries(this.rows)) {
			const t = live.tasks[taskId];
			// a final task allows no control at all (the hub answers 409 task_finished)
			// and an agent can't still be working once its task ended: show it as stopped
			out[taskId] = taskOpen(t)
				? list
				: list.map((a) =>
						isFinalAgent(a.status) ? (a.can.length ? { ...a, can: [] } : a) : { ...a, status: 'stopped', can: [], ended_at: a.ended_at ?? (ms(t?.finished_at) || null) }
					);
		}
		// a mission runs many cycles in one chat; each task numbers its helpers from 1, so number the
		// default "Agent N" names again across the whole chat (tasks oldest first)
		const byThread: Record<string, string[]> = {};
		for (const taskId of Object.keys(out)) {
			const th = live.tasks[taskId]?.thread_id || this.threads[taskId];
			if (th) (byThread[th] ??= []).push(taskId);
		}
		const startOf = (id: string) => ms(live.tasks[id]?.started_at) || Math.min(...(out[id] ?? []).map((a) => a.started_at ?? Infinity));
		for (const ids of Object.values(byThread)) {
			if (ids.length < 2) continue;
			ids.sort((a, b) => startOf(a) - startOf(b) || (a < b ? -1 : 1));
			const lists = ids.map((id) => out[id] ?? []);
			const renamed = renumberAgents(lists);
			ids.forEach((id, i) => (out[id] = renamed[i]!));
		}
		// delegated child tasks come after the hermes rows, oldest first
		const children = Object.values(live.tasks)
			.filter((t) => !!t.parent_task_id)
			.sort((x, y) => ms(x.started_at) - ms(y.started_at));
		const extra: Record<string, SubAgent[]> = {};
		for (const child of children) {
			const parent = child.parent_task_id as string;
			(extra[parent] ??= []).push(taskRow(child, parent));
		}
		for (const [parent, list] of Object.entries(extra)) out[parent] = out[parent] ? [...out[parent], ...list] : list;
		return out;
	});

	// ---- reads ----

	list(taskId: string, filter: AgentFilter = 'all'): SubAgent[] {
		const all = this.byTask[taskId] ?? [];
		switch (filter) {
			case 'active':
				return all.filter((a) => ACTIVE.includes(a.status));
			case 'needs_you':
				return all.filter((a) => a.status === 'waiting');
			case 'done':
				return all.filter((a) => a.status === 'done');
			case 'failed':
				// "did not finish": failed and stopped
				return all.filter((a) => a.status === 'failed' || a.status === 'stopped');
			default:
				return all;
		}
	}

	get(taskId: string, agentId: string): SubAgent | undefined {
		const all = this.byTask[taskId] ?? [];
		// hermes rows keep their index in byTask (task rows come after them): O(1) for the common case
		const i = this.idx.get(key(taskId, agentId));
		if (i !== undefined && all[i]?.id === agentId) return all[i];
		return all.find((a) => a.id === agentId);
	}

	/** the log of one agent (oldest first, capped at 500 lines); kept after the agent finished */
	log(taskId: string, agentId: string): AgentLogLine[] {
		return this.logs[key(taskId, agentId)] ?? [];
	}

	/** the tasks started by follow-ups to this helper, oldest first */
	followupTasks(taskId: string, agentId: string): string[] {
		return this.followups[key(taskId, agentId)] ?? [];
	}

	/**
	 * The 1:1 conversation with a helper: its log plus the answers of the follow-up runs (the
	 * assistant replies of those tasks, streaming ones included), oldest first.
	 */
	conversation(taskId: string, agentId: string): AgentLogLine[] {
		const base = this.log(taskId, agentId);
		const tasks = this.followupTasks(taskId, agentId);
		if (!tasks.length) return base;
		const threadId = live.tasks[taskId]?.thread_id || this.threads[taskId];
		const msgs = threadId ? (live.messages[threadId] ?? []) : [];
		const replies: AgentLogLine[] = msgs
			.filter((m) => m.role === 'assistant' && !!m.task_id && tasks.includes(m.task_id) && m.content.trim())
			.map((m) => ({ role: 'agent' as const, text: m.content, at: ms(m.created_at) }));
		return [...base, ...replies].sort((a, b) => a.at - b.at);
	}

	/** a helper that finished can still be messaged: that starts a follow-up run (POST .../followup) */
	canFollowup(taskId: string, agentId: string): boolean {
		const a = this.get(taskId, agentId);
		return !!a && a.kind === 'hermes' && isFinalAgent(a.status) && this.supported[taskId] !== false;
	}

	summary(taskId: string): AgentsSummary {
		const s: AgentsSummary = { total: 0, running: 0, waiting: 0, paused: 0, done: 0, failed: 0, stopped: 0, queued: 0, tokens_in: 0, tokens_out: 0, cost_usd: 0 };
		for (const a of this.byTask[taskId] ?? []) {
			s.total++;
			s[a.status]++;
			s.tokens_in += a.tokens_in || 0;
			s.tokens_out += a.tokens_out || 0;
			s.cost_usd += a.cost_usd || 0;
		}
		return s;
	}

	needsUser(taskId: string): SubAgent[] {
		return (this.byTask[taskId] ?? []).filter((a) => a.status === 'waiting');
	}

	/** every task that has agents, with its chat: newest first */
	allTasks(): { taskId: string; threadId: string }[] {
		const out: { taskId: string; threadId: string }[] = [];
		for (const id of Object.keys(this.byTask)) {
			if (!(this.byTask[id]?.length ?? 0)) continue;
			const threadId = live.tasks[id]?.thread_id || this.threads[id];
			if (threadId) out.push({ taskId: id, threadId });
		}
		const at = (id: string) => ms(live.tasks[id]?.started_at) || Math.min(...(this.byTask[id] ?? []).map((a) => a.started_at ?? Infinity));
		return out.sort((a, b) => at(b.taskId) - at(a.taskId));
	}

	tasksWithAgents(threadId: string): string[] {
		const ids = Object.keys(this.byTask).filter(
			(id) => (this.byTask[id]?.length ?? 0) > 0 && (live.tasks[id]?.thread_id || this.threads[id]) === threadId
		);
		const at = (id: string) => ms(live.tasks[id]?.started_at) || Math.min(...(this.byTask[id] ?? []).map((a) => a.started_at ?? Infinity));
		return ids.sort((a, b) => at(b) - at(a));
	}

	approvalFor(taskId: string, agentId: string): ApprovalRow | undefined {
		const a = this.get(taskId, agentId);
		// a delegated child task's questions live on the child task itself
		const rows = a?.kind === 'task' ? live.pendingApprovals(agentId) : live.pendingApprovals(taskId);
		return rows.find((r) => (a?.pending_approval && r.approval_id === a.pending_approval) || r.agent_id === agentId);
	}

	// ---- writes from the stream ----

	private nextN(taskId: string) {
		return (this.rows[taskId]?.length ?? 0) + 1;
	}

	/** index of a hermes row in rows[taskId], or -1 (O(1); rebuilt if rows were replaced elsewhere) */
	private indexOf(taskId: string, agentId: string): number {
		const list = this.rows[taskId];
		if (!list) return -1;
		const k = key(taskId, agentId);
		const i = this.idx.get(k);
		if (i !== undefined && list[i]?.id === agentId) return i;
		const j = list.findIndex((x) => x.id === agentId);
		if (j >= 0) this.idx.set(k, j);
		else this.idx.delete(k);
		return j;
	}

	/**
	 * Replace or append one hermes row in place: one index write on the reactive array instead of
	 * copying the whole list per event (300 helpers x many step events stays O(1) per event).
	 */
	private put(taskId: string, a: SubAgent) {
		const list = this.rows[taskId];
		if (!list) {
			this.rows[taskId] = [a];
			this.idx.set(key(taskId, a.id), 0);
			return;
		}
		const i = this.indexOf(taskId, a.id);
		if (i >= 0) list[i] = a;
		else {
			this.idx.set(key(taskId, a.id), list.length);
			list.push(a);
		}
	}

	private row(taskId: string, agentId: string): SubAgent | undefined {
		const i = this.indexOf(taskId, agentId);
		return i >= 0 ? this.rows[taskId]![i] : undefined;
	}

	/** the row to update, created minimal when unknown ("agent_updated for an unknown agent creates a minimal row") */
	private ensure(taskId: string, agentId: string): SubAgent {
		return this.row(taskId, agentId) ?? blank(taskId, agentId, this.nextN(taskId));
	}

	private addLog(taskId: string, agentId: string, line: AgentLogLine) {
		const k = key(taskId, agentId);
		const cur = this.logs[k];
		if (!cur) {
			this.logs[k] = [line];
			return;
		}
		// in place on the reactive array: no copy of up to 500 lines per streamed chunk
		const last = cur[cur.length - 1];
		if (line.role === 'agent' && last?.role === 'agent' && last.text.length + line.text.length <= LOG_LINE_MAX && !/\n\s*$/.test(last.text))
			cur[cur.length - 1] = { ...last, text: last.text + line.text };
		else cur.push(line);
		if (cur.length > MAX_LOG) cur.splice(0, cur.length - MAX_LOG);
	}

	apply(ev: StoredEvent): void {
		const p = ev.payload as { task_id?: string; agent_id?: string } | null;
		const taskId = p?.task_id;
		if (!taskId) return;
		if (ev.threadId && !this.threads[taskId]) this.threads[taskId] = ev.threadId;
		switch (ev.kind) {
			case 'agent_spawned': {
				const { agent } = ev.payload as AgentSpawnedPayload;
				if (!agent?.id || !ID_RE.test(agent.id)) return;
				const prev = this.row(taskId, agent.id);
				const known = prev && this.typed.has(key(taskId, agent.id));
				const n = normalize(agent, taskId, prev ? this.indexOf(taskId, prev.id) + 1 : this.nextN(taskId));
				// a repeated spawn event (first sight came twice) keeps what we already streamed
				if (known && prev) {
					n.steps = n.steps.length ? n.steps : prev.steps;
					n.output = n.output || prev.output;
					n.files = mergeFiles(prev.files, n.files);
				}
				this.typed.add(key(taskId, agent.id));
				this.put(taskId, n);
				break;
			}
			case 'agent_updated': {
				const { agent_id, patch } = ev.payload as AgentUpdatedPayload;
				if (!agent_id || !ID_RE.test(agent_id) || !patch || typeof patch !== 'object') return;
				const cur = this.ensure(taskId, agent_id);
				const { id: _i, task_id: _t, steps, output, files, ...rest } = patch;
				const next: SubAgent = { ...cur, ...rest };
				if (Array.isArray(steps)) next.steps = steps.slice(-MAX_STEPS);
				if (typeof output === 'string') next.output = clipOutput(output);
				if (Array.isArray(files)) next.files = mergeFiles(cur.files, files);
				// a final agent stays final (an out-of-order update never revives it)
				if (isFinalAgent(cur.status) && rest.status && !isFinalAgent(rest.status) && this.typed.has(key(taskId, agent_id))) next.status = cur.status;
				this.typed.add(key(taskId, agent_id));
				this.put(taskId, next);
				break;
			}
			case 'agent_step': {
				const { agent_id, step } = ev.payload as AgentStepPayload;
				if (!agent_id || !ID_RE.test(agent_id) || !step?.step_id) return;
				const cur = this.ensure(taskId, agent_id);
				const steps = upsertStep(cur.steps, step);
				const current_step = step.state === 'running' ? step.title : cur.current_step === step.title ? '' : cur.current_step;
				this.typed.add(key(taskId, agent_id));
				this.put(taskId, { ...cur, steps, current_step, started_at: cur.started_at ?? (step.started_at || null) });
				break;
			}
			case 'agent_message': {
				const { agent_id, line } = ev.payload as AgentMessagePayload;
				if (!agent_id || !ID_RE.test(agent_id) || !line || typeof line.text !== 'string') return;
				const cur = this.ensure(taskId, agent_id);
				const l: AgentLogLine = { role: line.role === 'user' || line.role === 'system' ? line.role : 'agent', text: line.text, at: line.at || ev.createdAt };
				this.typed.add(key(taskId, agent_id));
				this.put(taskId, l.role === 'agent' ? { ...cur, output: clipOutput(cur.output + l.text) } : cur);
				this.addLog(taskId, agent_id, l);
				break;
			}
			case 'agent_finished': {
				const f = ev.payload as AgentFinishedPayload;
				if (!f.agent_id || !ID_RE.test(f.agent_id)) return;
				const cur = this.ensure(taskId, f.agent_id);
				const status: AgentStatus = f.status === 'done' || f.status === 'failed' ? f.status : 'stopped';
				this.typed.add(key(taskId, f.agent_id));
				this.put(taskId, {
					...cur,
					status,
					summary: f.summary ?? cur.summary,
					...(f.error ? { error: f.error } : {}),
					ended_at: f.ended_at || ev.createdAt,
					tokens_in: f.tokens_in ?? cur.tokens_in,
					tokens_out: f.tokens_out ?? cur.tokens_out,
					...(f.cost_usd != null ? { cost_usd: f.cost_usd } : {}),
					files: mergeFiles(cur.files, f.files),
					current_step: '',
					pending_approval: null,
					// steps still marked running ended with the agent
					steps: cur.steps.map((s) => (s.state === 'running' ? { ...s, state: status === 'done' ? 'done' : 'error' } : s)),
					can: canFor(status, cur.kind, taskOpen(live.tasks[taskId]))
				});
				break;
			}
			case 'file': {
				// a helper's file was uploaded to the hub: its row gets the file_id (match by path or name)
				const p = ev.payload as FilePayload;
				const f = p?.file;
				if (!p.agent_id || !ID_RE.test(p.agent_id) || !f?.id || !f.name) return;
				const cur = this.ensure(taskId, p.agent_id);
				const hit = cur.files.find((x) => x.file_id === f.id || x.path === f.name || x.path.endsWith(`/${f.name}`));
				const add: AgentFile = { path: hit?.path ?? f.name, action: 'written', file_id: f.id };
				this.put(taskId, { ...cur, files: mergeFiles(cur.files, [add]) });
				break;
			}
			case 'subagent_delta': {
				const d = ev.payload as SubagentPayload;
				const id = d.subagent_id;
				if (!id || !ID_RE.test(id) || this.typed.has(key(taskId, id))) return;
				const cur = this.ensure(taskId, id);
				const status: AgentStatus = d.state === 'done' ? 'done' : d.state === 'error' || d.state === 'failed' ? 'failed' : 'running';
				const now = ev.createdAt;
				this.put(taskId, {
					...cur,
					goal: d.goal || cur.goal,
					status,
					output: clipOutput(cur.output + (d.text ?? '')),
					started_at: cur.started_at ?? now,
					ended_at: isFinalAgent(status) ? (cur.ended_at ?? now) : null,
					can: []
				});
				if (d.text) this.addLog(taskId, id, { role: 'agent', text: d.text, at: now });
				break;
			}
		}
	}

	reset(): void {
		this.rows = {};
		this.logs = {};
		this.threads = {};
		this.allPaused = {};
		this.busy = {};
		this.supported = {};
		this.followups = {};
		this.typed.clear();
		this.idx.clear();
		agentsPanel.close();
		agentsPanel.taskId = null;
		agentsPanel.filter = 'all';
	}

	/** GET /api/tasks/{id}/agents, merged with what events already gave (events win for streamed data) */
	async load(taskId: string): Promise<void> {
		try {
			const res = await api.agents(taskId);
			this.supported[taskId] = res.supported !== false;
			this.allPaused[taskId] = !!res.all_paused;
			for (const raw of res.agents ?? []) {
				if (!raw?.id || !ID_RE.test(raw.id) || raw.kind === 'task') continue;
				const prev = this.row(taskId, raw.id);
				const n = normalize(raw, taskId, prev ? this.indexOf(taskId, prev.id) + 1 : this.nextN(taskId));
				if (prev) {
					if (prev.steps.length >= n.steps.length) n.steps = prev.steps;
					if (prev.output.length >= n.output.length) n.output = prev.output;
					n.files = mergeFiles(prev.files, n.files);
					if (isFinalAgent(prev.status) && !isFinalAgent(n.status)) {
						n.status = prev.status;
						n.can = prev.can;
						n.ended_at = prev.ended_at;
						n.summary = n.summary || prev.summary;
					}
				}
				this.typed.add(key(taskId, raw.id));
				this.put(taskId, n);
			}
		} catch (e) {
			if (e instanceof ApiError && e.code === 'not_supported') this.supported[taskId] = false;
			// otherwise keep what the stream gave; the panel works from events alone
		}
	}

	// ---- controls ----

	private async run<T>(busyKey: string, action: string, fn: () => Promise<T>): Promise<{ ok: true; v: T } | { ok: false }> {
		if (this.busy[busyKey]) return { ok: false };
		this.busy[busyKey] = action;
		try {
			return { ok: true, v: await fn() };
		} catch (e) {
			toast.err(e);
			return { ok: false };
		} finally {
			const next = { ...this.busy };
			delete next[busyKey];
			this.busy = next;
		}
	}

	private refuse(text: string): false {
		toast.push('warn', text);
		return false;
	}

	private checkIds(taskId: string, agentId?: string): boolean {
		if (!taskId || (agentId !== undefined && !ID_RE.test(agentId))) return this.refuse('That agent is not known.');
		return true;
	}

	async message(taskId: string, agentId: string, text: string): Promise<boolean> {
		if (!this.checkIds(taskId, agentId)) return false;
		const t = text.trim();
		if (!t) return this.refuse('Write a message first.');
		if (bytes(t) > MAX_TEXT_BYTES) return this.refuse('That message is too long (16 KB at most).');
		const r = await this.run(key(taskId, agentId), 'message', () => api.messageAgent(taskId, agentId, t));
		if (!r.ok) return false;
		if (r.v?.status === 'rejected') {
			const name = this.get(taskId, agentId)?.name ?? 'This agent';
			return this.refuse(`${name} is not taking messages right now.`);
		}
		return true;
	}

	/**
	 * Message a helper that already finished (also when its task is over): the hub starts a new run on
	 * the same chat with the helper's goal, summary and files. Returns the new task id, or null.
	 * While the helper still runs use message().
	 */
	async followup(taskId: string, agentId: string, text: string): Promise<string | null> {
		if (!this.checkIds(taskId, agentId)) return null;
		const a = this.get(taskId, agentId);
		if (!a) {
			this.refuse('That agent is not known.');
			return null;
		}
		if (a.kind === 'task') {
			this.refuse('A delegated task cannot be messaged from here. Send a new message in the chat instead.');
			return null;
		}
		if (!isFinalAgent(a.status)) {
			// still working: a plain message reaches it at its next step
			return (await this.message(taskId, agentId, text)) ? taskId : null;
		}
		const t = text.trim();
		if (!t) {
			this.refuse('Write a message first.');
			return null;
		}
		if (bytes(t) > MAX_TEXT_BYTES) {
			this.refuse('That message is too long (16 KB at most).');
			return null;
		}
		const body = {
			text: t,
			name: a.name,
			goal: a.goal.slice(0, MAX_GOAL),
			summary: a.summary.slice(0, 16000),
			files: a.files.filter((f) => f.action === 'written').map((f) => f.path)
		};
		const r = await this.run(key(taskId, agentId), 'followup', () => api.followupAgent(taskId, agentId, body));
		if (!r.ok) return null;
		const newTask = r.v?.task_id ?? '';
		this.addLog(taskId, agentId, { role: 'user', text: t, at: Date.now() });
		if (newTask) {
			const k = key(taskId, agentId);
			this.followups = { ...this.followups, [k]: [...(this.followups[k] ?? []), newTask] };
		}
		return newTask || null;
	}

	private async simple(taskId: string, agentId: string, action: 'pause' | 'resume' | 'stop'): Promise<boolean> {
		if (!this.checkIds(taskId, agentId)) return false;
		const a = this.get(taskId, agentId);
		const call =
			a?.kind === 'task'
				? action === 'stop'
					? () => api.stopTask(agentId)
					: null
				: action === 'pause'
					? () => api.pauseAgent(taskId, agentId)
					: action === 'resume'
						? () => api.resumeAgent(taskId, agentId)
						: () => api.stopAgent(taskId, agentId);
		if (!call) return this.refuse('A delegated task can only be stopped.');
		return (await this.run(key(taskId, agentId), action, call)).ok;
	}

	pause(taskId: string, agentId: string) {
		return this.simple(taskId, agentId, 'pause');
	}
	resume(taskId: string, agentId: string) {
		return this.simple(taskId, agentId, 'resume');
	}
	stop(taskId: string, agentId: string) {
		return this.simple(taskId, agentId, 'stop');
	}

	private checkSpawn(b: { goal?: string; name?: string; role?: string; model?: string; context?: string }, needGoal: boolean): boolean {
		const goal = b.goal?.trim() ?? '';
		if (needGoal && !goal) return this.refuse('Say what the agent should do.');
		if (runes(goal) > MAX_GOAL) return this.refuse('The goal is too long (8000 characters at most).');
		if (b.name && runes(b.name) > 60) return this.refuse('The name is too long (60 characters at most).');
		if (b.role && runes(b.role) > 40) return this.refuse('The role is too long (40 characters at most).');
		if (b.model && !/^[A-Za-z0-9._:/@-]{1,128}$/.test(b.model)) return this.refuse('That model name is not valid.');
		if (b.context && runes(b.context) > MAX_GOAL) return this.refuse('The context is too long (8000 characters at most).');
		return true;
	}

	/** drop empty optional fields so the server applies its defaults */
	private clean<T extends object>(b: T): T {
		const out: Record<string, unknown> = {};
		for (const [k, v] of Object.entries(b)) {
			const s = typeof v === 'string' ? v.trim() : v;
			if (s !== '' && s != null) out[k] = s;
		}
		return out as T;
	}

	private adopt(taskId: string, agent: SubAgent | undefined): SubAgent | null {
		if (!agent?.id) return null;
		const prev = this.row(taskId, agent.id);
		// the agent_spawned event may already be here (and newer); keep it
		if (prev && this.typed.has(key(taskId, agent.id))) return this.get(taskId, agent.id) ?? prev;
		const n = normalize(agent, taskId, this.nextN(taskId));
		this.typed.add(key(taskId, agent.id));
		this.put(taskId, n);
		return this.get(taskId, agent.id) ?? n;
	}

	async retry(taskId: string, agentId: string, b: RetryAgentBody = {}): Promise<SubAgent | null> {
		if (!this.checkIds(taskId, agentId)) return null;
		if (this.get(taskId, agentId)?.kind === 'task') {
			this.refuse('A delegated task cannot be retried from here.');
			return null;
		}
		if (!this.checkSpawn(b, false)) return null;
		const r = await this.run(key(taskId, agentId), 'retry', () => api.retryAgent(taskId, agentId, this.clean(b)));
		return r.ok ? this.adopt(taskId, r.v?.agent) : null;
	}

	async spawn(taskId: string, b: SpawnAgentBody): Promise<SubAgent | null> {
		if (!this.checkIds(taskId) || !this.checkSpawn(b, true)) return null;
		const r = await this.run(key(taskId, '*'), 'spawn', () => api.spawnAgent(taskId, this.clean(b)));
		return r.ok ? this.adopt(taskId, r.v?.agent) : null;
	}

	async pauseAll(taskId: string): Promise<boolean> {
		if (!this.checkIds(taskId)) return false;
		const ok = (await this.run(key(taskId, '*'), 'pause_all', () => api.pauseAllAgents(taskId))).ok;
		if (ok) this.allPaused[taskId] = true;
		return ok;
	}

	async resumeAll(taskId: string): Promise<boolean> {
		if (!this.checkIds(taskId)) return false;
		const ok = (await this.run(key(taskId, '*'), 'resume_all', () => api.resumeAllAgents(taskId))).ok;
		if (ok) this.allPaused[taskId] = false;
		return ok;
	}

	async stopAll(taskId: string): Promise<boolean> {
		if (!this.checkIds(taskId)) return false;
		const children = (this.byTask[taskId] ?? []).filter((a) => a.kind === 'task' && !isFinalAgent(a.status));
		const ok = (await this.run(key(taskId, '*'), 'stop_all', async () => {
			const hermes = (this.rows[taskId]?.length ?? 0) > 0 || this.supported[taskId] !== false;
			if (hermes) await api.stopAllAgents(taskId);
			// delegated child tasks are stopped one by one (the hub's stop-all covers subagents only)
			await Promise.all(children.map((c) => api.stopTask(c.id)));
		})).ok;
		if (ok) this.allPaused[taskId] = false;
		return ok;
	}

	/**
	 * Answer an agent's approval or question (POST /api/tasks/{id}/respond). `text` answers a clarify
	 * question; otherwise `choice` approves (once/session/always) or denies.
	 */
	async answer(taskId: string, approvalId: string, choice: ApprovalChoice | 'deny', text?: string): Promise<boolean> {
		if (!taskId || !ID_RE.test(approvalId)) return false;
		// the question may belong to a delegated child task rather than this task
		const owner = live.pendingApprovals(taskId).some((r) => r.approval_id === approvalId)
			? taskId
			: (Object.keys(live.approvals).find((t) => live.pendingApprovals(t).some((r) => r.approval_id === approvalId)) ?? taskId);
		const row = live.pendingApprovals(owner).find((r) => r.approval_id === approvalId);
		const isClarify = row?.kind === 'clarify' || text !== undefined;
		const reply = text?.trim() ?? '';
		if (isClarify && choice !== 'deny' && !reply) return this.refuse('Write an answer first.');
		const r = await this.run(key(taskId, `approval:${approvalId}`), 'answer', () =>
			api.respond(
				owner,
				isClarify && choice !== 'deny'
					? { approval_id: approvalId, decision: 'answer', text: reply }
					: { approval_id: approvalId, decision: choice === 'deny' ? 'deny' : 'approve', choice }
			)
		);
		if (!r.ok) return false;
		if (isClarify && choice !== 'deny') live.markApproval(owner, approvalId, 'closed', { answer: reply });
		else live.markApproval(owner, approvalId, choice === 'deny' ? 'denied' : 'approved', { answer: choice });
		return true;
	}
}

/** panel UI state shared by INTEGRATION (opens it) and WEB-UI (renders it) */
class AgentsPanelState {
	open = $state(false);
	taskId = $state<string | null>(null);
	/** null = grid/list view */
	selectedId = $state<string | null>(null);
	/** full-screen view, mirrors ?agents=1 */
	full = $state(false);
	filter = $state<AgentFilter>('all');
	/** 1:1 view: the selected agent fills the main column (opened from the sidebar roster) */
	main = $state(false);
	/** "taskId/agentId:status" the user has looked at, so the sidebar can mark news with a dot */
	seen = $state<Record<string, true>>({});

	show(taskId: string, agentId: string | null = null): void {
		if (this.taskId !== taskId) this.filter = 'all';
		this.taskId = taskId;
		this.selectedId = agentId;
		this.open = true;
		this.main = false;
	}
	/** open one agent as a 1:1 conversation in the main column */
	talk(taskId: string, agentId: string): void {
		this.taskId = taskId;
		this.selectedId = agentId;
		this.open = false;
		this.full = false;
		this.main = true;
	}
	/** back to the main conversation */
	leave(): void {
		this.main = false;
		this.selectedId = null;
	}
	markSeen(a: SubAgent): void {
		const k = `${a.task_id}/${a.id}:${a.status}`;
		if (!this.seen[k]) this.seen = { ...this.seen, [k]: true };
	}
	/** finished, failed or asking, and the user has not looked since */
	isNews(a: SubAgent): boolean {
		if (a.status !== 'done' && a.status !== 'failed' && a.status !== 'waiting') return false;
		return !this.seen[`${a.task_id}/${a.id}:${a.status}`];
	}
	select(agentId: string | null): void {
		this.selectedId = agentId;
	}
	close(): void {
		this.open = false;
		this.full = false;
		if (!this.main) this.selectedId = null;
	}
	setFull(on: boolean): void {
		this.full = on;
		if (on) {
			this.open = true;
			this.main = false;
		}
	}
}

export const agentsPanel = new AgentsPanelState();
export const agents = new AgentsState();
