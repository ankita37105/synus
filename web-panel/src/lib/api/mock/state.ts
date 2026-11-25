// Shared state of the dev mock hub (see ./README.md): the persisted store `S` (stands in for the
// hub DB, kept in localStorage under synus.mock.state), the in-memory side stores that are never
// persisted (task run contexts, file contents, hub-stored key values), the sync event bus and the
// small response helpers every domain module uses. This module is a leaf: it only has type imports,
// so every other mock module can import it without init-order problems.
import type { AgentMockState } from './agent';
import type { MissionsMockStore, registerMissionsMock } from './missions';
import type { registerAgentsMock } from './agents';
import type { RoutinesMockStore } from './routines';
import type { registerPoolsMock } from './pools';
import type {
	Agent,
	Announcement,
	Bot,
	BotFolder,
	Connector,
	FileInfo,
	Message,
	Project,
	Rule,
	Schedule,
	Secret,
	SynusNode,
	SyncKind,
	Task,
	Thread,
	User
} from '../types';

export type Owned<T> = T & { user_id: string };
export type MockUser = User & { password_hash: string; is_admin: boolean; suspended: boolean };
export interface MockSession {
	id: string;
	user_id: string;
	token_hash: string;
	created_at: number;
	last_seen_at: number;
	user_agent: string;
}
const STATE_VERSION = 3;
export interface MockState {
	v: number;
	seq: number;
	users: MockUser[];
	sessions: MockSession[];
	/** last accepted envelope ts per `secretId:nodeId` (replay protection) */
	envTs: Record<string, number>;
	announcements: Announcement[];
	nodes: Owned<SynusNode>[];
	secrets: Owned<Secret>[];
	projects: Owned<Project>[];
	threads: Owned<Thread>[];
	messages: Owned<Message>[];
	tasks: Owned<Task>[];
	/** file metadata only; contents are kept in memory */
	files: Owned<FileInfo>[];
	schedules: Owned<Schedule>[];
	rules: Record<string, Rule[]>;
	agents: Record<string, Agent>;
	/** bots and their folders (mock/bots.ts) */
	bots: Owned<Bot>[];
	botFolders: Owned<BotFolder>[];
	/** connector metadata only: tokens and keys are never stored */
	connectors: Owned<Connector>[];
	/** per-server agent admin state (skills, jobs, memory, gateway ...), see mock/agent.ts */
	nodeAgents: AgentMockState;
	/** missions, per-chat settings, seen marks and task finish seqs (mock/missions.ts) */
	missions: MissionsMockStore['missions'];
	threadSettings: MissionsMockStore['threadSettings'];
	seen: MissionsMockStore['seen'];
	finishSeq: MissionsMockStore['finishSeq'];
	/** routines, runs, triggers and bot DMs (mock/routines.ts) */
	routinesMock?: RoutinesMockStore;
}
export interface MockEvent {
	user_id: string;
	seq_id: number;
	thread_id?: string;
	kind: SyncKind;
	payload: unknown;
	created_at: number;
}

const KEY = 'synus.mock.state';
export const sleep = (n: number) => new Promise<void>((r) => setTimeout(r, n));
export const rid = (p: string) => `${p}_${Math.random().toString(36).slice(2, 10)}`;

function load(): MockState {
	try {
		const raw = localStorage.getItem(KEY);
		if (raw) {
			const s = JSON.parse(raw) as MockState;
			if (s.v !== STATE_VERSION) throw new Error('old mock state'); // pre-hash/cookie format: start fresh
			// A reload kills any in-flight scripted task.
			for (const t of s.tasks)
				if (t.status === 'running' || t.status === 'waiting' || t.status === 'queued') {
					t.status = 'failed';
					t.error = 'The mock server restarted while this task was running.';
					t.finished_at = Date.now();
				}
			for (const n of s.nodes) if (n.status === 'installing') n.status = 'error';
			s.files ??= [];
			s.connectors ??= [];
			s.nodeAgents ??= {};
			s.missions ??= {};
			s.threadSettings ??= {};
			s.seen ??= {};
			s.finishSeq ??= {};
			s.bots ??= [];
			s.botFolders ??= [];
			return s;
		}
	} catch {
		/* fall through */
	}
	return {
		v: STATE_VERSION,
		seq: 0,
		users: [],
		sessions: [],
		envTs: {},
		announcements: [],
		nodes: [],
		secrets: [],
		projects: [],
		threads: [],
		messages: [],
		tasks: [],
		files: [],
		schedules: [],
		rules: {},
		agents: {},
		bots: [],
		botFolders: [],
		connectors: [],
		nodeAgents: {},
		missions: {},
		threadSettings: {},
		seen: {},
		finishSeq: {}
	};
}
export const S: MockState = load();
export const save = () => {
	try {
		localStorage.setItem(KEY, JSON.stringify(S));
	} catch {
		/* ignore */
	}
};

// ---- events ----
export const events: MockEvent[] = [];
export const listeners = new Set<(e: MockEvent) => void>();
export function emit(user_id: string, kind: SyncKind, payload: unknown, thread_id?: string) {
	const e: MockEvent = {
		user_id,
		seq_id: ++S.seq,
		kind,
		payload,
		created_at: Date.now(),
		...(thread_id ? { thread_id } : {})
	};
	events.push(e);
	// the seq a task finished at (digest and unread count tasks finished after the seen seq)
	const t = payload as Partial<Task> | null;
	if (kind === 'task_update' && t?.id && ['done', 'failed', 'stopped'].includes(String(t.status)) && !S.finishSeq[t.id]) S.finishSeq[t.id] = e.seq_id;
	save();
	listeners.forEach((l) => l(e));
}

// ---- helpers ----
export const json = (status: number, body?: unknown) =>
	new Response(body === undefined ? null : JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
export const fail = (status: number, code: string, message: string, extra: Record<string, unknown> = {}) =>
	json(status, { error: { code, message, ...extra } });

export const strip = <T extends { user_id: string }>(o: T): Omit<T, 'user_id'> => {
	const { user_id: _u, ...rest } = o;
	return rest;
};
export const mine = <T extends { user_id: string }>(l: T[], uid: string) => l.filter((x) => x.user_id === uid);
export const node = (uid: string, id: string) => S.nodes.find((n) => n.id === id && n.user_id === uid);

// ---- in-memory side stores (never persisted) ----

/** A running scripted task: stop flag, the resolver it waits on and the user's answer. */
export interface Ctx {
	stopped: boolean;
	wake: (() => void) | null;
	decision: 'approve' | 'deny' | null;
	/** the choice the user took (once, session, always, deny) and a clarify reply */
	choice?: string;
	answer?: string;
	/** a privileged approval only allows once or deny */
	privileged?: boolean;
	/** the approval or clarify id the task waits on */
	pendingId?: string;
}
export const ctxs = new Map<string, Ctx>();
/** messages sent while a task runs, by task id: the task answers them before it finishes */
export const inboxes = new Map<string, string[]>();
/** file contents by file id (only metadata lives in S.files) */
export const fileData = new Map<string, Blob>();
/** hub-stored model key values (cloud mode), by secret id. Memory only. */
export const hubKeys = new Map<string, string>();
/** the model list a hub-stored key last reported, by secret id */
export const hubModelLists = new Map<string, string[]>();

/**
 * Handles returned by the sub-mocks that other domains call at run time (set once by
 * ./submocks.ts while the route table is assembled; only read inside handlers and runs).
 */
export const svc = {} as {
	missions: ReturnType<typeof registerMissionsMock>;
	agents: ReturnType<typeof registerAgentsMock>;
	pools: ReturnType<typeof registerPoolsMock>;
};
