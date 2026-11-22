// Dev mock (VITE_MOCK=1, `npm run dev:mock`): an in-browser Synus hub so the whole
// UI can be demoed without the backend. It implements the contract in
// docs/SYNUS-API.md: cookie sessions + CSRF header, account/sessions, admin and
// announcements, nodes (host-key confirm, install progress, key fingerprints), sealed
// secrets (the ciphertext is genuinely opened with a mock node key and the v1 envelope
// is validated like a real node would), projects (pinned to a server, 'auto' server choice,
// 409 no_server_available / project_busy, a per-project task lock), threads, and a scripted
// streaming task that can delegate a child task to another server.
//
// Cloud mode (v3.1): keys with meta.storage "hub" are accepted as plain values over the
// "HTTPS" call and kept ONLY IN MEMORY (never in localStorage); GET /api/models, POST
// /api/secrets/{id}/test, runs with node_id "cloud" (also the fallback of "auto" when no server
// qualifies) that stream text, run a fake web_search and create a fake .docx (a `file` event),
// and files CRUD. File contents live in memory; only their metadata is persisted.
//
// State persists in localStorage under synus.mock.state and stands in for the hub DB:
// passwords are stored as PBKDF2 hashes, session tokens as SHA-256 hashes, and it never
// contains secret values. The session cookie (`synus_session`) is a plain JS-visible
// cookie here only because a mock cannot set HttpOnly; the real hub does.
//
// Admin rule (same as the hub): the first account ever registered is an admin.
// Test hooks live on window.__synusMock (see bottom of the file).
import { isValidSecretId, mockNodeKeys, pubkeyFingerprint, sha256Hex } from '$lib/crypto/seal';
import { validateBaseUrl } from '$lib/util/url';
import { urlPlaceholders } from '$lib/util/connectors';
import { registerNodesMock } from './mock/nodes';
import { registerFleetMock } from './mock/fleet';
import { registerFleetViewMock } from './mock/fleetView';
import { registerAgentsMock, runAgentsDemo } from './mock/agents';
import { registerSettingsMock } from './mock/settings';
import { registerPoolsMock } from './mock/pools';
import { registerAgentMock, type AgentMockState } from './mock/agent';
import { registerMissionsMock, type MissionsMockStore } from './mock/missions';
import { registerMemoryMock } from './mock/memory';
import type {
	AdminUser,
	Agent,
	Announcement,
	CatalogEntry,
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
} from './types';

type Owned<T> = T & { user_id: string };
type MockUser = User & { password_hash: string; is_admin: boolean; suspended: boolean };
interface MockSession {
	id: string;
	user_id: string;
	token_hash: string;
	created_at: number;
	last_seen_at: number;
	user_agent: string;
}
const STATE_VERSION = 3;
interface MockState {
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
	/** connector metadata only: tokens and keys are never stored */
	connectors: Owned<Connector>[];
	/** per-server agent admin state (skills, jobs, memory, gateway ...), see mock/agent.ts */
	nodeAgents: AgentMockState;
	/** missions, per-chat settings, seen marks and task finish seqs (mock/missions.ts) */
	missions: MissionsMockStore['missions'];
	threadSettings: MissionsMockStore['threadSettings'];
	seen: MissionsMockStore['seen'];
	finishSeq: MissionsMockStore['finishSeq'];
}
interface MockEvent {
	user_id: string;
	seq_id: number;
	thread_id?: string;
	kind: SyncKind;
	payload: unknown;
	created_at: number;
}

const KEY = 'synus.mock.state';
const sleep = (n: number) => new Promise<void>((r) => setTimeout(r, n));
const rid = (p: string) => `${p}_${Math.random().toString(36).slice(2, 10)}`;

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
		connectors: [],
		nodeAgents: {},
		missions: {},
		threadSettings: {},
		seen: {},
		finishSeq: {}
	};
}
const S: MockState = load();
const save = () => {
	try {
		localStorage.setItem(KEY, JSON.stringify(S));
	} catch {
		/* ignore */
	}
};

// ---- events ----
const events: MockEvent[] = [];
const listeners = new Set<(e: MockEvent) => void>();
function emit(user_id: string, kind: SyncKind, payload: unknown, thread_id?: string) {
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

export class MockSocket {
	readyState = 0;
	onopen: ((e: Event) => void) | null = null;
	onmessage: ((e: MessageEvent) => void) | null = null;
	onclose: ((e: CloseEvent) => void) | null = null;
	onerror: ((e: Event) => void) | null = null;
	private userId: string | undefined;
	private off: (() => void) | null = null;

	/** Authenticates with the session cookie, like a same-origin WebSocket upgrade. */
	constructor() {
		setTimeout(async () => {
			const a = await authenticate();
			if (!a || a.user.suspended) return this.close();
			this.userId = a.user.id;
			this.readyState = 1;
			this.onopen?.(new Event('open'));
		}, 40);
	}
	private deliver(es: MockEvent[]) {
		const frames = es.map((e) => ({
			seq_id: e.seq_id,
			thread_id: e.thread_id,
			kind: e.kind,
			payload: e.payload,
			created_at: new Date(e.created_at).toISOString()
		}));
		this.onmessage?.({ data: JSON.stringify(frames) } as MessageEvent);
	}
	send(data: string) {
		const { last_seq_id = 0 } = JSON.parse(data) as { last_seq_id?: number };
		const missed = events.filter((e) => e.user_id === this.userId && e.seq_id > last_seq_id);
		if (missed.length) this.deliver(missed);
		const l = (e: MockEvent) => e.user_id === this.userId && this.deliver([e]);
		listeners.add(l);
		this.off = () => listeners.delete(l);
	}
	close() {
		if (this.readyState === 3) return;
		this.readyState = 3;
		this.off?.();
		this.onclose?.({} as CloseEvent);
	}
}

// ---- helpers ----
const json = (status: number, body?: unknown) =>
	new Response(body === undefined ? null : JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
const fail = (status: number, code: string, message: string, extra: Record<string, unknown> = {}) =>
	json(status, { error: { code, message, ...extra } });

const strip = <T extends { user_id: string }>(o: T): Omit<T, 'user_id'> => {
	const { user_id: _u, ...rest } = o;
	return rest;
};
const pubUser = (u: MockUser): User => ({
	id: u.id,
	email: u.email,
	name: u.name,
	created_at: u.created_at,
	is_admin: u.is_admin
});
const adminUser = (u: MockUser): AdminUser => ({
	id: u.id,
	email: u.email,
	name: u.name,
	created_at: u.created_at,
	is_admin: u.is_admin,
	suspended: u.suspended,
	nodes: S.nodes.filter((n) => n.user_id === u.id).length
});

// ---- passwords (PBKDF2, stand-in for the hub's hash) and the session cookie ----
const b64 = (a: Uint8Array) => btoa(String.fromCharCode(...a));
const unb64 = (t: string) => Uint8Array.from(atob(t), (c) => c.charCodeAt(0));
const ITER = 60_000;
async function pbkdf2(pw: string, salt: Uint8Array) {
	const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(pw), 'PBKDF2', false, ['deriveBits']);
	const bits = await crypto.subtle.deriveBits(
		{ name: 'PBKDF2', hash: 'SHA-256', salt: salt as BufferSource, iterations: ITER },
		key,
		256
	);
	return new Uint8Array(bits);
}
async function hashPassword(pw: string): Promise<string> {
	const salt = crypto.getRandomValues(new Uint8Array(16));
	return `pbkdf2$${ITER}$${b64(salt)}$${b64(await pbkdf2(pw, salt))}`;
}
async function verifyPassword(pw: string, stored: string): Promise<boolean> {
	const [, , salt, hash] = stored.split('$');
	if (!salt || !hash) return false;
	const got = await pbkdf2(pw, unb64(salt));
	const want = unb64(hash);
	let diff = got.length ^ want.length;
	for (let i = 0; i < got.length; i++) diff |= got[i]! ^ (want[i] ?? 0);
	return diff === 0;
}

const COOKIE = 'synus_session';
const readCookie = (): string | null => {
	const m = document.cookie.match(new RegExp(`(?:^|; )${COOKIE}=([^;]*)`));
	return m ? decodeURIComponent(m[1] as string) : null;
};
const setCookie = (t: string) => {
	document.cookie = `${COOKIE}=${encodeURIComponent(t)}; Path=/; SameSite=Strict; Max-Age=2592000`;
};
const clearCookie = () => {
	document.cookie = `${COOKIE}=; Path=/; SameSite=Strict; Max-Age=0`;
};

async function authenticate(): Promise<{ user: MockUser; session: MockSession } | null> {
	const token = readCookie();
	if (!token) return null;
	const h = await sha256Hex(token);
	const session = S.sessions.find((x) => x.token_hash === h);
	const user = session && S.users.find((x) => x.id === session.user_id);
	return session && user ? { user, session } : null;
}

function fingerprint(): string {
	const a = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
	let s = '';
	for (let i = 0; i < 43; i++) s += a[Math.floor(Math.random() * a.length)];
	return `SHA256:${s}`;
}

// ---- nodes ----
const keyCache = new Map<string, Awaited<ReturnType<typeof mockNodeKeys>>>();
async function keysFor(nodeId: string) {
	let k = keyCache.get(nodeId);
	if (!k) {
		k = await mockNodeKeys(`mock-node-${nodeId}`);
		keyCache.set(nodeId, k);
	}
	return k;
}

async function runInstall(nodeId: string, uid: string, fromPhase: number) {
	const phases: [NonNullable<import('./types').NodeStatusPayload['phase']>, string[]][] = [
		['connecting', ['Connecting over SSH', 'Host key verified', 'Detected Ubuntu 24.04 (x86_64)']],
		[
			'installing_deps',
			['apt-get update', 'Installing python3, git, ripgrep, ffmpeg', 'Installing node 22 and uv']
		],
		[
			'installing_agent',
			['Downloading agent bundle 0.1.0', 'Verifying checksum (sha256 ok)', 'Creating user "synus"']
		],
		['starting', ['Generating server key pair (stays on this machine)', 'Starting synus-agent.service']]
	];
	const node = () => S.nodes.find((n) => n.id === nodeId);
	for (let p = fromPhase; p < phases.length; p++) {
		const [phase, lines] = phases[p] as (typeof phases)[number];
		for (const line of lines) {
			await sleep(650);
			if (!node()) return;
			emit(uid, 'node_status', { node: nodeId, phase, log_line: line });
		}
	}
	await sleep(700);
	const n = node();
	if (!n) return;
	const k = await keysFor(nodeId);
	const fp = await pubkeyFingerprint(k.publicKeyB64);
	Object.assign(n, {
		status: 'online',
		pubkey: k.publicKeyB64,
		pubkey_fingerprint: fp,
		agent_version: '0.1.0',
		last_seen: Date.now(),
		resources: {
			cpu_pct: 4 + Math.round(Math.random() * 10),
			mem_used_mb: 520 + Math.round(Math.random() * 300),
			mem_total_mb: 4096,
			disk_used_gb: 6.4,
			disk_total_gb: 80
		}
	});
	if (!S.schedules.some((s) => s.user_id === uid)) {
		S.schedules.push(
			{
				id: rid('sch'),
				user_id: uid,
				node_id: nodeId,
				name: 'Nightly backup of ~/synus/projects',
				cron: '0 2 * * *',
				enabled: true,
				next_run: Date.now() + 5 * 3600_000,
				last_status: null
			},
			{
				id: rid('sch'),
				user_id: uid,
				node_id: nodeId,
				name: 'Weekly dependency update check',
				cron: '0 9 * * 1',
				enabled: false,
				next_run: null,
				last_status: 'ok'
			}
		);
	}
	save();
	emit(uid, 'node_status', { node: nodeOut(n), phase: 'done', log_line: 'Synus agent is online' });
}

// ---- scripted task ----
interface Ctx {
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
const ctxs = new Map<string, Ctx>();
/** messages sent while a task runs, by task id: the task answers them before it finishes */
const inboxes = new Map<string, string[]>();

/** Like the hub's loop draining its inbox: answer every message that arrived during the run. */
async function answerInbox(uid: string, task: Owned<Task>, ctx: Ctx): Promise<boolean> {
	const tid = task.thread_id;
	for (;;) {
		const box = inboxes.get(task.id) ?? [];
		const next = box.shift();
		if (next === undefined) break;
		const reply = `Got your follow-up: "${next.slice(0, 80)}". I took it into account in this task.`;
		const mid = rid('msg');
		const chunks = reply.match(/\S+\s*/g) ?? [reply];
		for (let i = 0; i < chunks.length; i += 3) {
			if (!(await wait(ctx, 30))) return false;
			emit(uid, 'delta', { task_id: task.id, message_id: mid, text: chunks.slice(i, i + 3).join('') }, tid);
		}
		const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
		S.messages.push(msg);
		save();
		emit(uid, 'message', strip(msg), tid);
	}
	inboxes.delete(task.id);
	return true;
}

async function wait(ctx: Ctx, n: number) {
	await sleep(n);
	return !ctx.stopped;
}

/**
 * Bypass is on for the task's chat: the approval is granted without a card (like approval_mode "off"
 * on the agent). Shows a short done step so the user still sees what was allowed.
 */
function bypassed(uid: string, task: Owned<Task>, ctx: Ctx, what: string): boolean {
	if (!missionsMock.bypass(uid, task.thread_id)) return false;
	ctx.decision = 'approve';
	ctx.choice = 'once';
	emit(uid, 'step', { task_id: task.id, step_id: rid('byp'), title: `Allowed automatically: ${what}`, state: 'done', tool: 'approval', detail: 'Bypass is on for this chat', elapsed_ms: 0 }, task.thread_id);
	return true;
}

// Scripted approval runs (keywords in the prompt pick the scenario, so every card is demoable):
//   "privileged" / "install nginx"  -> a root-helper approval (once or deny only, exact command shown)
//   "allow always" / "choices"      -> an approval offering once, session, always and deny
//   "ask me" / "clarify"            -> the agent asks a question and waits for the reply
async function approvalFlow(uid: string, task: Owned<Task>, prompt: string, ctx: Ctx): Promise<boolean | null> {
	const kind = /privileged|install nginx|apt install/i.test(prompt)
		? 'privileged'
		: /allow always|choices/i.test(prompt)
			? 'choices'
			: /ask me|clarify/i.test(prompt)
				? 'clarify'
				: null;
	if (!kind) return null;
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const halt = () => {
		update({ status: 'stopped', finished_at: Date.now() });
		ctxs.delete(task.id);
		return false;
	};
	emit(uid, 'step', { task_id: task.id, step_id: 'a1', title: 'Looking at the server', state: 'running', tool: 'terminal', detail: '$ uname -a', elapsed_ms: 0 }, tid);
	if (!(await wait(ctx, 600))) return halt();
	task.steps_done += 1;
	emit(uid, 'step', { task_id: task.id, step_id: 'a1', title: 'Looking at the server', state: 'done', tool: 'terminal', detail: '$ uname -a', elapsed_ms: 600 }, tid);
	const id = rid(kind === 'clarify' ? 'clr' : 'apr');
	ctx.pendingId = id;
	ctx.privileged = kind === 'privileged';
	const auto = kind !== 'clarify' && bypassed(uid, task, ctx, kind === 'privileged' ? 'Install nginx on your server' : 'Restart the web service');
	if (auto) {
		ctx.pendingId = undefined;
	} else if (kind === 'clarify') {
		emit(uid, 'clarify_request', { task_id: task.id, clarify_id: id, question: 'Which domain should I point at this server?', choices: ['example.com', 'my-app.dev'] }, tid);
	} else if (kind === 'privileged') {
		emit(uid, 'approval_request', {
			task_id: task.id, approval_id: id, kind: 'privileged', summary: 'Install nginx on your server',
			command: 'apt-get install -y nginx', choices: ['once', 'session', 'always', 'deny'],
			privileged: { verb: 'apt install', args: ['nginx'], detail: 'Installs the nginx package system-wide (needs root).' }
		}, tid);
	} else {
		emit(uid, 'approval_request', {
			task_id: task.id, approval_id: id, summary: 'Restart the web service?',
			command: 'systemctl --user restart app.service', choices: ['once', 'session', 'always', 'deny']
		}, tid);
	}
	if (!auto) {
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return halt();
		update({ status: 'running' });
	}
	const reply =
		kind === 'clarify'
			? `Thanks. I will use ${ctx.answer}.`
			: ctx.decision === 'approve'
				? `Done. You approved this (${ctx.choice}).`
				: 'Okay, I did not change anything (denied).';
	const mid = rid('msg');
	const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
	emit(uid, 'delta', { task_id: task.id, message_id: mid, text: reply }, tid);
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	if (!(await answerInbox(uid, task, ctx))) return halt();
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
	return true;
}

// A scripted connector run: when the user mentions email and has Google connected, the agent
// searches Gmail, then asks before sending (gmail_send is a side-effect tool).
async function connectorFlow(uid: string, task: Owned<Task>, prompt: string, ctx: Ctx): Promise<boolean | null> {
	if (!/e-?mail|gmail/i.test(prompt)) return null;
	if (!S.connectors.some((c) => c.user_id === uid && c.type === 'google' && c.status === 'connected')) return null;
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const step = async (id: string, title: string, tool: string, args: Record<string, unknown>, dur: number) => {
		const detail = JSON.stringify(args);
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'running', tool, detail, elapsed_ms: 0 }, tid);
		if (!(await wait(ctx, dur))) return false;
		task.steps_done += 1;
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'done', tool, detail, elapsed_ms: dur }, tid);
		emit(uid, 'task_update', strip(task), tid);
		return true;
	};
	const halt = () => {
		update({ status: 'stopped', finished_at: Date.now() });
		ctxs.delete(task.id);
		return false;
	};
	if (!(await step('g1', 'Searching Gmail', 'gmail_search', { query: 'from:me newer_than:7d' }, 700))) return halt();
	const args = { to: 'sam@example.com', subject: 'Weekly update', body: 'Hi Sam, here is the weekly update you asked for. Best, Synus' };
	if (!bypassed(uid, task, ctx, 'Send the weekly update to sam@example.com')) {
		emit(uid, 'approval_request', {
			task_id: task.id,
			approval_id: rid('apr'),
			summary: 'Send the weekly update to sam@example.com',
			tool: 'gmail_send',
			args
		}, tid);
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return halt();
		update({ status: 'running' });
	}
	const sent = ctx.decision === 'approve';
	if (sent && !(await step('g2', 'Sending an email', 'gmail_send', args, 600))) return halt();
	const reply = sent ? 'Done. I sent the weekly update to sam@example.com.' : 'Okay, I did not send anything. The draft is ready whenever you want it.';
	const mid = rid('msg');
	const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
	emit(uid, 'delta', { task_id: task.id, message_id: mid, text: reply }, tid);
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
	return true;
}

async function runTask(uid: string, task: Owned<Task>, prompt: string) {
	const ctx: Ctx = { stopped: false, wake: null, decision: null };
	ctxs.set(task.id, ctx);
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const step = async (
		id: string,
		title: string,
		tool: string,
		detail: string,
		dur: number
	): Promise<boolean> => {
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'running', tool, detail, elapsed_ms: 0 }, tid);
		if (!(await wait(ctx, dur))) return false;
		task.steps_done += 1;
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'done', tool, detail, elapsed_ms: dur }, tid);
		emit(uid, 'task_update', strip(task), tid);
		return true;
	};
	const stop = () => update({ status: 'stopped', finished_at: Date.now() });

	await sleep(500);
	update({ status: 'running' });
	if (/\bseo\b/i.test(prompt)) return void (await runAgentsDemo({ ...agentsMock, wait: (n) => wait(ctx, n), gate: ctx }, uid, task, tid).finally(() => ctxs.delete(task.id)));
	if ((await connectorFlow(uid, task, prompt, ctx)) !== null) return;
	if ((await approvalFlow(uid, task, prompt, ctx)) !== null) return;
	if (!(await wait(ctx, 1200))) return stop();

	if (!(await step('s1', 'Reading your request and planning the work', 'plan', `Goal: ${prompt.slice(0, 120)}`, 1400)))
		return stop();
	if (!(await step('s2', 'Creating the project folder', 'terminal', '$ mkdir -p ~/synus/projects/tetris-mobile && cd ~/synus/projects/tetris-mobile\n$ npm create vite@latest . -- --template vanilla-ts', 1800)))
		return stop();

	// Cross-server delegation: the agent hands a sub-task to another of the user's servers.
	if (/delegate/i.test(prompt)) {
		const online = S.nodes.filter((x) => x.user_id === uid && x.status === 'online');
		const target = online.find((x) => x.id !== task.node_id) ?? online[0];
		if (target) {
			const child: Owned<Task> = {
				id: rid('tsk'), user_id: uid, thread_id: tid, node_id: target.id, parent_task_id: task.id,
				title: 'Check the staging environment', status: 'running', mode: 'fast', model: task.model,
				started_at: Date.now(), finished_at: null, steps_done: 0
			};
			S.tasks.push(child);
			emit(uid, 'task_update', strip(child), tid);
			emit(uid, 'step', { task_id: child.id, step_id: 'c1', title: 'Checking disk and memory on this server', state: 'running', tool: 'terminal', detail: '$ df -h && free -m', elapsed_ms: 0 }, tid);
			if (!(await wait(ctx, 1000))) return stop();
			emit(uid, 'step', { task_id: child.id, step_id: 'c1', title: 'Checking disk and memory on this server', state: 'done', tool: 'terminal', detail: '$ df -h && free -m', elapsed_ms: 1000 }, tid);
			child.steps_done = 1;
			child.status = 'done';
			child.finished_at = Date.now();
			emit(uid, 'task_update', strip(child), tid);
		}
	}

	// two-subagent demo: old saved "team" tasks, or any game-building prompt
	if (task.mode === 'team' || /\bgame\b/i.test(prompt)) {
		const subs = [
			{ id: 'a1', goal: 'Game engine: tetromino movement, rotation, line clears', lines: ['Defining the 7 tetrominoes and rotation tables. ', 'Implementing collision checks against the board. ', 'Line clear and scoring: 100 / 300 / 500 / 800. '] },
			{ id: 'a2', goal: 'Mobile UI: swipe and tap controls, responsive canvas', lines: ['Setting up a 10x20 canvas that scales to the screen. ', 'Swipe left/right to move, tap to rotate, swipe down to drop. ', 'Adding haptic feedback and a pause button. '] }
		];
		for (const s of subs) emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'running' }, tid);
		for (let i = 0; i < 3; i++) {
			for (const s of subs) {
				if (!(await wait(ctx, 700))) return stop();
				emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'running', text: s.lines[i] }, tid);
			}
		}
		for (const s of subs) emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'done' }, tid);
	} else if (task.mode === 'deep') {
		if (!(await step('s3', 'Implementing the game loop and pieces', 'editor', 'Wrote src/game.ts (212 lines), src/pieces.ts (64 lines)', 2200))) return stop();
	}

	if (!(await step('s4', 'Installing dependencies and running the tests', 'terminal', '$ npm install\nadded 41 packages in 6s\n$ npm test\n 12 passed', 2000)))
		return stop();

	if (task.mode !== 'fast' && bypassed(uid, task, ctx, 'Publish the game with nginx')) {
		if (!(await step('s5', 'Publishing with nginx', 'terminal', '$ sudo cp -r dist/* /var/www/tetris\n$ sudo nginx -s reload', 1600)))
			return stop();
	} else if (task.mode !== 'fast') {
		const approvalId = rid('apr');
		emit(uid, 'approval_request', {
			task_id: task.id,
			approval_id: approvalId,
			summary: 'Publish the game on your server with nginx so you can open it on your phone?',
			command: 'sudo cp -r dist/* /var/www/tetris && sudo nginx -s reload'
		}, tid);
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return stop();
		update({ status: 'running' });
		if (ctx.decision === 'approve') {
			if (!(await step('s5', 'Publishing with nginx', 'terminal', '$ sudo cp -r dist/* /var/www/tetris\n$ sudo nginx -s reload', 1600)))
				return stop();
		}
	}

	const deployed = task.mode !== 'fast' && ctx.decision === 'approve';
	const reply =
		`Done. I built a mobile-friendly Tetris-style game in \`~/synus/projects/tetris-mobile\`.\n\n` +
		`**What's in it**\n- Seven pieces with rotation, ghost piece and line-clear scoring\n- Swipe and tap controls sized for thumbs\n- A pause button and a saved high score\n\n` +
		(deployed
			? `It's live on your server. Open it from your phone on the same network.\n\n`
			: `I left it unpublished${task.mode === 'fast' ? '' : ' as you asked'}. To try it locally:\n\n`) +
		'```bash\ncd ~/synus/projects/tetris-mobile\nnpm run dev -- --host\n```\n\n' +
		`Want me to add sound effects, or package it as an installable PWA next?`;

	const mid = rid('msg');
	const chunks = reply.match(/\S+\s*/g) ?? [reply];
	for (let i = 0; i < chunks.length; i += 2) {
		if (!(await wait(ctx, 45))) return stop();
		emit(uid, 'delta', { task_id: task.id, message_id: mid, text: chunks.slice(i, i + 2).join('') }, tid);
	}
	const msg: Owned<Message> = {
		id: mid,
		user_id: uid,
		thread_id: tid,
		role: 'assistant',
		content: reply,
		task_id: task.id,
		created_at: Date.now()
	};
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	if (!(await answerInbox(uid, task, ctx))) return stop();
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
}

// ---- cloud task (runs "on Synus": built-in agent with web_search / fetch_url / create_file) ----
const FILE_KINDS: { re: RegExp; kind: 'docx' | 'pdf' | 'xlsx' | 'pptx' | 'png' | 'html'; mime: string; label: string }[] = [
	{ re: /landing page|web ?page|website|\bhtml\b/i, kind: 'html', mime: 'text/html', label: 'web page' },
	{ re: /slides|pptx|presentation|powerpoint|\bdeck\b/i, kind: 'pptx', mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', label: 'presentation' },
	{ re: /\b(png|image|picture|drawing)\b/i, kind: 'png', mime: 'image/png', label: 'image' },
	{ re: /excel|xlsx|spreadsheet/i, kind: 'xlsx', mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', label: 'spreadsheet' },
	{ re: /\bpdf\b/i, kind: 'pdf', mime: 'application/pdf', label: 'PDF' },
	{ re: /word|docx|document|report|memo|letter/i, kind: 'docx', mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', label: 'document' }
];
async function runCloudTask(uid: string, task: Owned<Task>, prompt: string, secretId: string) {
	const ctx: Ctx = { stopped: false, wake: null, decision: null };
	ctxs.set(task.id, ctx);
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const stop = () => {
		update({ status: 'stopped', finished_at: Date.now() });
		ctxs.delete(task.id);
	};
	const step = async (id: string, title: string, tool: string, detail: string, dur: number) => {
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'running', tool, detail, elapsed_ms: 0 }, tid);
		if (!(await wait(ctx, dur))) return false;
		task.steps_done += 1;
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'done', tool, detail, elapsed_ms: dur }, tid);
		emit(uid, 'task_update', strip(task), tid);
		return true;
	};
	await sleep(300);
	update({ status: 'running' });

	if (badKey(hubKeys.get(secretId))) {
		emit(uid, 'step', { task_id: task.id, step_id: 'm1', title: 'Calling the model', state: 'error', tool: 'model', detail: 'The provider rejected this key (401 Unauthorized).', elapsed_ms: 200 }, tid);
		update({ status: 'failed', finished_at: Date.now(), error: 'The model provider rejected your key. Check it in Settings → Models.' });
		ctxs.delete(task.id);
		return;
	}

	if ((await connectorFlow(uid, task, prompt, ctx)) !== null) return;
	const wantsSearch = /search|research|find|latest|news|compare|look up/i.test(prompt);
	const kind = FILE_KINDS.find((k) => k.re.test(prompt));
	let sources: string[] = [];
	if (wantsSearch) {
		const query = prompt.replace(/\[Attached file:[^\]]*\]/g, '').replace(/\s+/g, ' ').trim().slice(0, 80);
		if (!(await step('c1', 'Searching the web', 'web_search', JSON.stringify({ query, max_results: 5 }), 900))) return stop();
		sources = ['https://example.com/pricing-guide', 'https://example.org/cloud-comparison'];
		if (!(await step('c2', 'Reading a page', 'fetch_url', JSON.stringify({ url: sources[0] }), 700))) return stop();
	}
	const created: Owned<FileInfo>[] = [];
	if (kind) {
		const filename = ({ docx: 'report.docx', pdf: 'report.pdf', xlsx: 'data.xlsx', pptx: 'deck.pptx', png: 'picture.png', html: 'landing.html' } as const)[kind.kind];
		if (!(await step('c3', 'Creating a file', 'create_file', JSON.stringify({ kind: kind.kind, filename }), 800))) return stop();
		const text = `Mock ${kind.label} generated by Synus cloud.\n\nRequest: ${prompt}\n${sources.length ? `\nSources:\n${sources.map((x) => `- ${x}`).join('\n')}\n` : ''}`;
		const blob =
			kind.kind === 'png' ? await mockPng() : kind.kind === 'html' ? new Blob([mockHtml(prompt)], { type: kind.mime }) : new Blob([text], { type: kind.mime });
		const file: Owned<FileInfo> = {
			id: rid('fil'), user_id: uid, name: filename, mime: kind.mime, size: blob.size,
			created_at: new Date().toISOString(), task_id: task.id, thread_id: tid
		};
		fileData.set(file.id, blob);
		S.files.push(file);
		created.push(file);
		save();
		emit(uid, 'file', { task_id: task.id, file: strip(file) }, tid);
	}

	const reply =
		`Done, this ran on Synus cloud.\n\n` +
		(wantsSearch ? `I searched the web and read **${sources[0]}**.\n\n` : '') +
		(created.length ? `I created **${created[0]!.name}** for you. You can download it below.\n\n` : `Here is a short answer to: ${prompt.slice(0, 120)}\n\n`) +
		`Want me to change anything?`;
	const mid = rid('msg');
	const chunks = reply.match(/\S+\s*/g) ?? [reply];
	for (let i = 0; i < chunks.length; i += 2) {
		if (!(await wait(ctx, 35))) return stop();
		emit(uid, 'delta', { task_id: task.id, message_id: mid, text: chunks.slice(i, i + 2).join('') }, tid);
	}
	const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	if (!(await answerInbox(uid, task, ctx))) return stop();
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
}

/** A complete, self-contained page like the one a cloud model writes with create_file kind "html". */
function mockHtml(prompt: string): string {
	const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]!);
	const topic = esc(prompt.replace(/\[Attached file:[^\]]*\]/g, '').trim().slice(0, 80) || 'Your product');
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${topic}</title>
<style>
  :root { --ink: #111; --paper: #fafaf7; }
  * { box-sizing: border-box; }
  body { margin: 0; font-family: system-ui, sans-serif; color: var(--ink); background: var(--paper); }
  header { padding: 72px 24px 48px; text-align: center; background: linear-gradient(160deg, #fff7ed, #fde68a); }
  h1 { font-size: clamp(32px, 6vw, 56px); margin: 0 0 12px; letter-spacing: -0.03em; }
  p.lead { font-size: 18px; max-width: 36rem; margin: 0 auto 24px; color: #444; }
  button { font: inherit; padding: 12px 22px; border-radius: 999px; border: 0; background: var(--ink); color: #fff; cursor: pointer; }
  section { display: grid; gap: 16px; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); padding: 40px 24px; max-width: 960px; margin: 0 auto; }
  .card { background: #fff; border: 1px solid #eee; border-radius: 16px; padding: 20px; }
</style>
</head>
<body>
<header>
  <h1 id="title">${topic}</h1>
  <p class="lead">A mock landing page made by Synus cloud, shown in a sandboxed preview.</p>
  <button id="cta" type="button">Get started</button>
</header>
<section>
  <div class="card"><h3>Fast</h3><p>Loads instantly, no external requests.</p></div>
  <div class="card"><h3>Responsive</h3><p>Looks right on phones and desktops.</p></div>
  <div class="card"><h3>Self-contained</h3><p>Inline CSS and JS in one file.</p></div>
</section>
<script>
  document.getElementById('cta').addEventListener('click', function () { this.textContent = 'Thanks!'; });
  document.body.dataset.ready = 'yes';
</script>
</body>
</html>
`;
}

// Test hook: simulate a hub whose installer has not been stamped yet.
let installerStamped = true;

// ---- router ----
type Handler = (a: {
	uid: string;
	/** id of the session making the request */
	sid: string;
	body: Record<string, any>;
	/** set for multipart uploads */
	form?: FormData;
	m: RegExpMatchArray;
	q: URLSearchParams;
}) => Promise<Response> | Response;
interface Route {
	method: string;
	re: RegExp;
	auth: boolean;
	h: Handler;
}
const routes: Route[] = [];
const route = (method: string, path: string, auth: boolean, h: Handler) =>
	routes.push({ method, re: new RegExp(`^${path}$`), auth, h });

const onboarding = (uid: string) => ({
	has_model: S.secrets.some((s) => s.user_id === uid && s.kind === 'model'),
	has_node: S.nodes.some((n) => n.user_id === uid && n.status === 'online'),
	has_agent_name: !!S.agents[uid]?.name
});
const mine = <T extends { user_id: string }>(l: T[], uid: string) => l.filter((x) => x.user_id === uid);
const node = (uid: string, id: string) => S.nodes.find((n) => n.id === id && n.user_id === uid);

async function newSession(u: MockUser) {
	const token = `mock_${rid('tok')}${rid('x')}${rid('y')}`;
	const now = Date.now();
	S.sessions.push({
		id: rid('ses'),
		user_id: u.id,
		token_hash: await sha256Hex(token),
		created_at: now,
		last_seen_at: now,
		user_agent: navigator.userAgent
	});
	setCookie(token); // the hub does this with an HttpOnly cookie
	save();
	// The hub's body also carries `token` for scripts; the web app ignores it.
	return json(200, { token, user: pubUser(u) });
}

route('GET', '/api/health', false, () => json(200, { ok: true, version: 'mock' }));

route('POST', '/api/register', false, async ({ body }) => {
	const email = String(body.email ?? '').trim().toLowerCase();
	if (!/^\S+@\S+\.\S+$/.test(email)) return fail(400, 'invalid_email', 'Enter a valid email address.');
	const pw = String(body.password ?? '');
	if (pw.length < 8 || pw.length > 72) return fail(400, 'weak_password', 'Password must be at least 8 characters.');
	if (S.users.some((u) => u.email === email)) return fail(409, 'email_taken', 'An account with this email already exists.');
	const u: MockUser = {
		id: rid('usr'),
		email,
		name: String(body.name || email.split('@')[0]),
		password_hash: await hashPassword(pw),
		created_at: new Date().toISOString(),
		is_admin: S.users.length === 0, // first account ever registered
		suspended: false
	};
	S.users.push(u);
	S.rules[u.id] = [
		{ id: rid('rule'), action: 'Read and write files in my projects folder', mode: 'auto' },
		{ id: rid('rule'), action: 'Install packages with npm, pip or apt', mode: 'ask' },
		{ id: rid('rule'), action: 'Spend money or place orders', mode: 'hand_off' }
	];
	return newSession(u);
});
route('POST', '/api/login', false, async ({ body }) => {
	const email = String(body.email ?? '').trim().toLowerCase();
	const u = S.users.find((x) => x.email === email);
	if (!u || !(await verifyPassword(String(body.password ?? ''), u.password_hash)))
		return fail(401, 'invalid_credentials', 'Email or password is incorrect.');
	if (u.suspended) return fail(403, 'account_suspended', 'This account has been suspended.');
	return newSession(u);
});
route('POST', '/api/logout', true, ({ sid }) => {
	S.sessions = S.sessions.filter((x) => x.id !== sid);
	clearCookie();
	save();
	return json(204);
});
route('GET', '/api/me', true, ({ uid }) => {
	const u = S.users.find((x) => x.id === uid);
	return u ? json(200, { user: pubUser(u), onboarding: onboarding(uid) }) : fail(401, 'unauthorized', 'Please log in.');
});
route('GET', '/api/agent', true, ({ uid }) => json(200, S.agents[uid] ?? { name: '', avatar: { shape: 'orb', color: '#2f7bff' } }));
route('PUT', '/api/agent', true, ({ uid, body }) => {
	const name = String(body.name ?? '').trim();
	if (!name) return fail(400, 'invalid_name', 'Give your agent a name.');
	S.agents[uid] = { name, avatar: body.avatar };
	save();
	return json(200, S.agents[uid]);
});

route('GET', '/api/nodes', true, ({ uid }) => json(200, { nodes: mine(S.nodes, uid).map(nodeOut) }));
route('POST', '/api/nodes', true, async ({ uid, body }) => {
	if (!installerStamped) return fail(503, 'installer_not_stamped', 'installer is not available');
	const { name, host, port, username, auth } = body;
	if (!name || !host || !username) return fail(400, 'invalid_request', 'Name, host and username are required.');
	if (auth?.type === 'password' && !auth.password) return fail(400, 'invalid_request', 'Enter the SSH password.');
	if (auth?.type === 'key' && !String(auth.private_key ?? '').includes('PRIVATE KEY')) return fail(400, 'invalid_key', 'That does not look like a private key (expected a PEM block).');
	if (/^(10\.|192\.168\.|127\.|localhost)/.test(String(host))) return fail(422, 'host_not_allowed', 'Private and local addresses cannot be used. Use your VPS public IP or hostname.');
	if (String(host).startsWith('bad')) return fail(502, 'connect_failed', `Couldn't connect to ${host}:${port}. Check the address and that SSH is running.`);
	await sleep(900);
	const n: Owned<SynusNode> = {
		id: rid('node'),
		user_id: uid,
		name: String(name),
		host: String(host),
		port: Number(port) || 22,
		status: 'pending_host_confirm',
		host_fingerprint: fingerprint(),
		pubkey: '',
		pubkey_fingerprint: '',
		agent_version: '',
		resources: null,
		last_seen: null,
		created_at: new Date().toISOString()
	};
	S.nodes.push(n);
	save();
	return json(202, { node: nodeOut(n) });
});
route('POST', '/api/nodes/join-token', true, ({ uid, body }) => {
	if (!installerStamped) return fail(503, 'installer_not_stamped', 'installer is not available');
	const name = String(body.name ?? '').trim();
	if (!name) return fail(400, 'invalid_request', 'Give this server a name.');
	const n: Owned<SynusNode> = {
		id: rid('node'),
		user_id: uid,
		name,
		host: '',
		port: 22,
		status: 'installing',
		host_fingerprint: '',
		pubkey: '',
		pubkey_fingerprint: '',
		agent_version: '',
		resources: null,
		last_seen: null,
		created_at: new Date().toISOString()
	};
	S.nodes.push(n);
	const jt = `jt_${rid('a')}${rid('b')}`;
	save();
	// pretend the user ran the command a few seconds later
	setTimeout(() => void runInstall(n.id, uid, 1), 6000);
	return json(200, {
		node: nodeOut(n),
		join_token: jt,
		command: `curl -fsSL ${location.origin}/install.sh | sudo bash -s -- ${jt}`
	});
});
route('POST', '/api/nodes/([^/]+)/confirm-host', true, ({ uid, body, m }) => {
	const n = node(uid, m[1] as string);
	if (!n) return fail(404, 'not_found', 'Server not found.');
	if (n.status !== 'pending_host_confirm') return fail(409, 'bad_state', 'This server is not waiting for confirmation.');
	if (body.fingerprint !== n.host_fingerprint) return fail(400, 'fingerprint_mismatch', 'The fingerprint does not match the one the server presented.');
	n.status = 'installing';
	save();
	void runInstall(n.id, uid, 0);
	return json(202, { node: nodeOut(n) });
});
route('POST', '/api/nodes/([^/]+)/update', true, ({ uid, m }) => {
	const n = node(uid, m[1] as string);
	if (!n) return fail(404, 'not_found', 'Server not found.');
	n.status = 'updating';
	emit(uid, 'node_status', { node: nodeOut(n) });
	setTimeout(() => {
		n.status = 'online';
		n.agent_version = '0.1.1';
		emit(uid, 'node_status', { node: nodeOut(n), phase: 'done' });
	}, 2500);
	return json(202);
});
route('DELETE', '/api/nodes/([^/]+)', true, ({ uid, m }) => {
	const n = node(uid, m[1] as string);
	if (!n) return fail(404, 'not_found', 'Server not found.');
	S.nodes = S.nodes.filter((x) => x !== n);
	delete S.nodeAgents[n.id];
	for (const s of S.secrets) s.nodes = s.nodes.filter((id) => id !== n.id);
	save();
	return json(204);
});

// GET/PATCH /api/me/settings (mock/settings.ts)
registerSettingsMock({ route: (method, path, h) => route(method, path, true, h), json, fail });

// retry-install / repair / logs / restart / accept_delegations (mock/nodes.ts)
registerNodesMock({
	route: (method, path, h) => route(method, path, true, h),
	getNode: async (uid, id) => {
		const n = node(uid, id);
		return n ? (strip(n) as SynusNode) : undefined;
	},
	// the hooks pass uid '' (any user's node)
	patchNode: async (uid, id, fields) => {
		const n = S.nodes.find((x) => x.id === id && (!uid || x.user_id === uid));
		if (!n) return;
		Object.assign(n, fields);
		save();
		emit(n.user_id, 'node_status', { node: nodeOut(n) });
	},
	progress: (uid, id, phase, line) => {
		const uids = uid ? [uid] : [S.nodes.find((x) => x.id === id)?.user_id ?? ''];
		for (const u of uids) emit(u, 'node_status', { node: id, ...(phase ? { phase } : {}), ...(line ? { log_line: line } : {}) });
	},
	json,
	fail
});
// fleet plans and claims (mock/fleet.ts)
registerFleetMock({ route: (method, path, h) => route(method, path, true, h), json, fail });
registerFleetViewMock({ route: (method, path, h) => route(method, path, true, h), json, threads: (uid) => S.threads.filter((t) => t.user_id === uid) });
// missions, per-chat Bypass, seen marks, digest and unread (mock/missions.ts)
const missionsMock = registerMissionsMock({
	route: (method, path, h) => route(method, path, true, h),
	json,
	fail,
	emit,
	save,
	store: () => S,
	threads: () => S.threads,
	tasks: () => S.tasks,
	messages: () => S.messages,
	files: () => S.files,
	pending: (uid, threadId) =>
		S.tasks
			.filter((t) => t.user_id === uid && t.thread_id === threadId && t.status === 'waiting' && ctxs.get(t.id)?.pendingId)
			.map((t) => ({ task_id: t.id, kind: 'approval' as const, text: `“${t.title}” is waiting for your answer.` }))
});
const agentsMock = registerAgentsMock({
	route: (method, path, h) => route(method, path, true, h),
	json,
	fail,
	emit,
	wait: (n) => sleep(n).then(() => true),
	getTask: (uid, id) => S.tasks.find((t) => t.id === id && t.user_id === uid),
	addMessage: (msg) => {
		S.messages.push(msg);
		save();
	},
	bypass: (uid, threadId) => missionsMock.bypass(uid, threadId),
	addFile: (uid, f) => {
		const file: Owned<FileInfo> = {
			id: rid('fil'), user_id: uid, name: f.name, mime: f.mime, size: f.content.length,
			created_at: new Date().toISOString(), task_id: f.task_id, thread_id: f.thread_id
		};
		fileData.set(file.id, new Blob([f.content], { type: f.mime }));
		S.files.push(file);
		save();
		return strip(file) as FileInfo;
	},
	startTask: (uid, threadId, title) => {
		const thr = S.threads.find((x) => x.id === threadId && x.user_id === uid);
		const task: Owned<Task> = {
			id: rid('tsk'), user_id: uid, thread_id: threadId, node_id: thr?.node_id || 'mock', title: title.slice(0, 80),
			status: 'running', mode: 'fast', model: 'mock-model', started_at: Date.now(), finished_at: null, steps_done: 0
		};
		S.tasks.push(task);
		if (thr) thr.updated_at = Date.now();
		save();
		emit(uid, 'task_update', strip(task), threadId);
		return task;
	}
});
// agent admin proxy: /api/nodes/{id}/agent/*, /agent-config, /platform-token (mock/agent.ts)
registerAgentMock({
	route: (method, path, h) => route(method, path, true, h),
	getNode: (uid, id) => node(uid, id),
	state: () => S.nodeAgents,
	save
});

/** Test hook only: the last envelope each secret was opened with, value redacted. Never persisted. */
const envelopeLog: Record<string, Record<string, unknown>> = {};

/**
 * What a real node does with a sealed blob: open it with its private key and validate the v1
 * envelope. Everything the node would trust comes from the envelope, so the checks below fail
 * loudly if the browser built it wrong (wrong id/kind/meta, replayed ts, bad value shape).
 */
async function openSealed(
	uid: string,
	kind: 'model' | 'env',
	secretId: string,
	label: string,
	meta: Record<string, any>,
	sealed: Record<string, string>
): Promise<Response | null> {
	const ids = Object.keys(sealed ?? {});
	if (ids.length === 0) return fail(400, 'no_targets', 'Select at least one server.');
	const commits: [string, number][] = [];
	const bad = (code: string, msg: string) => fail(400, code, msg);
	for (const id of ids) {
		const n = node(uid, id);
		if (!n || !n.pubkey) return bad('unknown_node', 'One of the selected servers is unavailable.');
		let plain = '';
		try {
			plain = (await keysFor(id)).open(sealed[id] as string);
		} catch {
			return bad('bad_ciphertext', 'The encrypted value could not be opened by that server.');
		}
		let env: Record<string, any>;
		try {
			env = JSON.parse(plain);
			if (!env || typeof env !== 'object' || Array.isArray(env)) throw new Error();
		} catch {
			return bad('bad_envelope', 'The encrypted value is not a valid envelope.');
		}
		if (env.v !== 1) return bad('bad_envelope', 'Unsupported envelope version.');
		if (typeof env.id !== 'string' || !isValidSecretId(env.id) || env.id !== secretId)
			return bad('envelope_mismatch', 'The envelope id does not match this secret.');
		if (env.kind !== kind) return bad('envelope_mismatch', 'The envelope kind does not match this secret.');
		if (env.label !== label) return bad('envelope_mismatch', 'The envelope label does not match this secret.');
		const now = Math.floor(Date.now() / 1000);
		if (!Number.isInteger(env.ts) || env.ts > now + 300) return bad('bad_envelope', 'The envelope timestamp is invalid.');
		const tsKey = `${secretId}:${id}`;
		if (env.ts < (S.envTs[tsKey] ?? 0)) return bad('replay_rejected', 'This envelope is older than the one already stored.');
		if (kind === 'model') {
			if (typeof env.value !== 'string' || !env.value) return bad('bad_payload', 'The key was empty.');
			if (typeof env.provider !== 'string' || env.provider !== meta.provider)
				return bad('envelope_mismatch', 'The envelope provider does not match.');
			if (env.base_url !== undefined && !/^https:\/\//i.test(String(env.base_url)))
				return bad('invalid_base_url', 'The node only accepts https base URLs.');
			if (meta.provider === 'custom' && !env.base_url) return bad('invalid_base_url', 'A custom provider needs a base URL.');
			for (const f of ['base_url', 'default_model'] as const)
				if ((env[f] ?? undefined) !== (meta[f] ?? undefined))
					return bad('envelope_mismatch', `The envelope ${f} does not match.`);
		} else {
			const v = env.value;
			if (!v || typeof v !== 'object' || typeof v.username !== 'string' || typeof v.password !== 'string' || !v.username || !v.password)
				return bad('bad_payload', 'Env secrets need a username and password.');
			if (typeof v.extra !== 'string') return bad('bad_payload', 'Env secrets need an extra field (may be empty).');
			if (env.site_url !== meta.site_url) return bad('envelope_mismatch', 'The envelope site_url does not match.');
		}
		commits.push([tsKey, env.ts]);
		envelopeLog[secretId] = { ...env, value: '[redacted]' };
		console.info(`[mock] node ${id} unlocked a ${kind} envelope for ${secretId}; value not logged`);
	}
	for (const [k, ts] of commits) S.envTs[k] = ts;
	return null;
}
function ackLater(uid: string, secretId: string, nodeIds: string[]) {
	nodeIds.forEach((nid, i) =>
		setTimeout(() => emit(uid, 'secret_ack', { secret_id: secretId, node_id: nid, ok: true }), 600 + i * 250)
	);
}

route('GET', '/api/secrets', true, ({ uid }) => json(200, { secrets: mine(S.secrets, uid).map(strip) }));
// ---- hub-stored model keys (cloud mode). Plain values live in memory only. ----
const PROVIDERS = ['openai', 'anthropic', 'openrouter', 'google', 'xai', 'groq', 'deepseek', 'mistral', 'together', 'fireworks', 'ollama', 'custom'];
const STYLES = ['openai_chat', 'openai_responses', 'anthropic_messages'];
const hubKeys = new Map<string, string>();
const hubModelLists = new Map<string, string[]>();
const badKey = (v: string | undefined) => !!v && /bad|invalid/i.test(v);
const isHub = (s: { meta: unknown }) => (s.meta as { storage?: string })?.storage === 'hub';
/** a key whose value contains "many-models" lists 200 fake models (like an OpenRouter or gateway key does) */
const manyModels = () => Array.from({ length: 200 }, (_, i) => `vendor-${String(i % 8)}/model-${String(i + 1).padStart(3, '0')}`);
const MODEL_LISTS: Record<string, string[]> = {
	openai: ['gpt-4.1', 'gpt-4.1-mini', 'o4-mini'],
	anthropic: ['claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-opus-5-5'],
	openrouter: ['anthropic/claude-sonnet-4.5', 'openai/gpt-4.1'],
	google: ['gemini-2.5-pro', 'gemini-2.5-flash'],
	xai: ['grok-4'],
	groq: ['llama-3.3-70b-versatile'],
	deepseek: ['deepseek-chat', 'deepseek-reasoner'],
	mistral: ['mistral-large-latest'],
	together: ['meta-llama/Llama-3.3-70B-Instruct-Turbo'],
	fireworks: ['accounts/fireworks/models/llama-v3p3-70b-instruct'],
	ollama: ['llama3.2', 'qwen2.5'],
	custom: ['custom-model-1', 'custom-model-2']
};
registerMemoryMock({ route: (method, path, h) => route(method, path, true, h), json, fail }); // shared memory + notes (mock/memory.ts)
// model pools (mock/pools.ts): GET/POST /api/pools, PUT/DELETE /api/pools/{id}, /test, /health
const poolsMock = registerPoolsMock({
	route: (method, path, h) => route(method, path, true, h),
	json,
	fail,
	keys: (uid) => mine(S.secrets, uid).filter((s) => s.kind === 'model').map((s) => ({ id: s.id, label: s.label, hub: isHub(s) })),
	keyValue: (id) => hubKeys.get(id)
});
function createHubSecret(uid: string, body: Record<string, any>): Response {
	if (body.kind !== 'model') return fail(400, 'invalid_kind', 'Only model keys can be stored on Synus.');
	const meta = (body.meta ?? {}) as Record<string, any>;
	if (typeof body.value !== 'string' || !body.value.trim()) return fail(400, 'invalid_request', 'Paste your API key.');
	if (!PROVIDERS.includes(meta.provider)) return fail(400, 'invalid_provider', 'Unknown provider.');
	if (meta.api_style && !STYLES.includes(meta.api_style)) return fail(400, 'invalid_api_style', 'Unknown API style.');
	if (meta.provider === 'custom' || meta.base_url) {
		const bad = validateBaseUrl(String(meta.base_url ?? ''));
		if (bad) return fail(400, 'invalid_base_url', bad);
	}
	const now = new Date().toISOString();
	const s: Owned<Secret> = {
		id: body.id, user_id: uid, kind: 'model', label: String(body.label), nodes: [], created_at: now, updated_at: now,
		meta: {
			storage: 'hub', provider: meta.provider,
			api_style: meta.api_style ?? (meta.provider === 'anthropic' ? 'anthropic_messages' : 'openai_chat'),
			...(meta.base_url ? { base_url: meta.base_url } : {}),
			...(meta.default_model ? { default_model: meta.default_model } : {})
		}
	};
	hubKeys.set(s.id, body.value.trim());
	if (/many-models/i.test(body.value)) hubModelLists.set(s.id, manyModels());
	S.secrets.push(s);
	save();
	return json(201, { secret: strip(s) });
}

route('POST', '/api/secrets', true, async ({ uid, body }) => {
	if (body.kind !== 'model' && body.kind !== 'env') return fail(400, 'invalid_kind', 'Unknown secret kind.');
	if (!String(body.label ?? '').trim()) return fail(400, 'invalid_request', 'A label is required.');
	if (typeof body.id !== 'string' || !isValidSecretId(body.id)) return fail(400, 'invalid_id', 'A secret id generated by the browser is required.');
	if (S.secrets.some((x) => x.id === body.id)) return fail(409, 'id_taken', 'That secret id already exists.');
	if (body.meta?.storage === 'hub') return createHubSecret(uid, body);
	const bad = await openSealed(uid, body.kind, body.id, String(body.label), body.meta ?? {}, body.sealed);
	if (bad) return bad;
	const now = new Date().toISOString();
	const s: Owned<Secret> = { id: body.id, user_id: uid, kind: body.kind, label: body.label, meta: body.meta ?? {}, nodes: Object.keys(body.sealed), created_at: now, updated_at: now };
	S.secrets.push(s);
	save();
	ackLater(uid, s.id, s.nodes);
	return json(201, { secret: strip(s) });
});
route('POST', '/api/secrets/([^/]+)/test', true, ({ uid, m }) => {
	const s = S.secrets.find((x) => x.id === m[1] && x.user_id === uid);
	if (!s) return fail(404, 'not_found', 'Not found.');
	if (!isHub(s)) return fail(400, 'not_hub_key', 'Only keys stored on Synus can be tested here.');
	if (badKey(hubKeys.get(s.id))) return json(200, { ok: false, error: 'The provider rejected this key (401 Unauthorized).' });
	const provider = (s.meta as { provider: string }).provider;
	const models = /many-models/i.test(hubKeys.get(s.id) ?? '') ? manyModels() : (MODEL_LISTS[provider] ?? []);
	hubModelLists.set(s.id, models);
	return json(200, { ok: true, models });
});
route('GET', '/api/models', true, ({ uid }) => {
	const out: { secret_id: string; provider: string; model: string; label: string; storage: 'hub' | 'node' }[] = [];
	for (const s of mine(S.secrets, uid)) {
		if (s.kind !== 'model') continue;
		const meta = s.meta as { provider: string; default_model?: string };
		const storage = isHub(s) ? 'hub' : 'node';
		const list = [...(storage === 'hub' ? (hubModelLists.get(s.id) ?? []) : [])];
		if (meta.default_model && !list.includes(meta.default_model)) list.unshift(meta.default_model);
		for (const model of list) out.push({ secret_id: s.id, provider: meta.provider, model, label: s.label, storage });
	}
	// like the hub: a virtual "auto" entry when a key stored on Synus can run
	if (out.some((x) => x.storage === 'hub')) out.unshift({ secret_id: '', provider: 'auto', model: 'auto', label: 'Auto (best for each task)', storage: 'hub' });
	return json(200, { models: [...out, ...poolsMock.modelEntries(uid)] });
});
route('PUT', '/api/secrets/([^/]+)', true, async ({ uid, body, m }) => {
	const s = S.secrets.find((x) => x.id === m[1] && x.user_id === uid);
	if (!s) return fail(404, 'not_found', 'Not found.');
	if (isHub(s) && body.meta && !(typeof body.value === 'string' && body.value.trim())) {
		const o = (s.meta ?? {}) as Record<string, any>;
		const n = body.meta as Record<string, any>;
		if (['provider', 'base_url', 'api_style'].some((k) => (o[k] ?? '') !== (n[k] ?? '')))
			return fail(400, 'value_required', 'Re-enter the API key to change the provider, base URL or API style.');
	}
	if (isHub(s) && typeof body.value === 'string' && body.value.trim()) {
		hubKeys.set(s.id, body.value.trim());
		hubModelLists.delete(s.id);
	}
	if (body.sealed) {
		const bad = await openSealed(uid, s.kind, s.id, String(body.label ?? s.label), (body.meta ?? s.meta) as Record<string, any>, body.sealed);
		if (bad) return bad;
		const ids = Object.keys(body.sealed);
		s.nodes = [...new Set([...s.nodes, ...ids])];
		ackLater(uid, s.id, ids);
	}
	if (body.label) s.label = body.label;
	if (body.meta) s.meta = body.meta;
	s.updated_at = new Date().toISOString();
	save();
	return json(200, { secret: strip(s) });
});
route('DELETE', '/api/secrets/([^/]+)', true, ({ uid, m }) => {
	S.secrets = S.secrets.filter((x) => !(x.id === m[1] && x.user_id === uid));
	hubKeys.delete(m[1] as string);
	hubModelLists.delete(m[1] as string);
	poolsMock.dropSecret(m[1] as string);
	save();
	return json(204);
});

const OPEN = ['running', 'waiting'];
/** a node as the hub sends it: online servers report how busy they are (contract 6.1) */
function nodeOut(n: Owned<SynusNode>): SynusNode {
	const out = strip(n) as SynusNode;
	if (n.status !== 'online') return out;
	const on = S.tasks.filter((t) => t.node_id === n.id);
	const running = on.filter((t) => OPEN.includes(t.status)).length;
	return {
		...out,
		capacity: { max_runs: 4, running: Math.min(4, running), queued: on.filter((t) => t.status === 'queued').length, max_helpers: 16, helpers_running: 0 }
	};
}
/** is another task of this project running (queued ones wait their turn)? */
function projectBusy(projectId: string, exceptTaskId?: string) {
	const tids = new Set(S.threads.filter((x) => x.project_id === projectId).map((x) => x.id));
	return S.tasks.some((x) => x.id !== exceptTaskId && tids.has(x.thread_id) && OPEN.includes(x.status));
}
const noKeyNodes = new Set<string>();
/** every body POSTed to /api/threads/{id}/messages, for tests to check the node_id the panel sends */
const sendLog: Record<string, unknown>[] = [];
/** why a server cannot take a run right now (null = ready): the reasons of the hub's no_server_ready */
function nodeNotReady(n: SynusNode): 'offline' | 'installing' | 'updating' | 'agent_down' | 'error' | 'no_model_key' | null {
	if (n.status === 'installing' || n.status === 'pending_host_confirm') return 'installing';
	if (n.status === 'updating') return 'updating';
	if (n.status === 'error') return 'error';
	if (n.status !== 'online') return 'offline';
	if (n.install_phase && n.install_phase !== 'done') return 'installing';
	if (n.agent_ok === false) return 'agent_down';
	if (noKeyNodes.has(n.id)) return 'no_model_key';
	return null;
}
/** the hub's "auto" choice: online, has an acked model key, enough disk/memory, lowest load score */
function bestNode(uid: string): Owned<SynusNode> | undefined {
	let best: { n: Owned<SynusNode>; score: number } | undefined;
	for (const n of mine(S.nodes, uid)) {
		if (n.status !== 'online') continue;
		if (!S.secrets.some((s) => s.user_id === uid && s.kind === 'model' && s.nodes.includes(n.id))) continue;
		const r = n.resources;
		const memPct = r && r.mem_total_mb ? (r.mem_used_mb / r.mem_total_mb) * 100 : 0;
		if (r && (r.disk_total_gb - r.disk_used_gb < 2 || memPct > 90)) continue;
		const running = S.tasks.filter((x) => x.node_id === n.id && OPEN.includes(x.status)).length;
		const score = running * 30 + (r?.cpu_pct ?? 0) * 0.5 + memPct * 0.5;
		if (!best || score < best.score) best = { n, score };
	}
	return best?.n;
}
const slugify = (s: string) => s.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'project';

route('GET', '/api/projects', true, ({ uid }) => json(200, { projects: mine(S.projects, uid).map(strip) }));
route('POST', '/api/projects', true, ({ uid, body }) => {
	const name = String(body.name ?? '').trim();
	if (!name || name.length > 80) return fail(400, 'invalid_name', 'Give the project a name (up to 80 characters).');
	if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'That server does not exist.');
	let slug = slugify(name);
	const taken = new Set(mine(S.projects, uid).map((p) => p.slug));
	for (let i = 2; taken.has(slug); i++) slug = `${slugify(name)}-${i}`;
	const now = new Date().toISOString();
	const p: Owned<Project> = { id: rid('prj'), user_id: uid, name, slug, node_id: body.node_id ?? null, status: 'active', max_parallel: 4, created_at: now, updated_at: now };
	S.projects.push(p);
	save();
	return json(201, { project: strip(p) });
});
// the hub accepts PATCH and PUT for project edits
const updateProjectRoute: Handler = ({ uid, body, m }) => {
	const p = S.projects.find((x) => x.id === m[1] && x.user_id === uid);
	if (!p) return fail(404, 'not_found', 'Project not found.');
	if ('name' in body) {
		const name = String(body.name ?? '').trim();
		if (!name || name.length > 80) return fail(400, 'invalid_name', 'Give the project a name (up to 80 characters).');
		p.name = name;
	}
	if (body.max_parallel !== undefined) {
		const n = Number(body.max_parallel);
		if (!Number.isInteger(n) || n < 1 || n > 32) return fail(400, 'invalid_max_parallel', 'Pick a whole number from 1 to 32.');
		p.max_parallel = n;
	}
	if (body.status !== undefined) {
		if (body.status !== 'active' && body.status !== 'archived') return fail(400, 'invalid_status', 'Status must be active or archived.');
		p.status = body.status;
	}
	if ('node_id' in body && body.node_id !== p.node_id) {
		if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'That server does not exist.');
		if (projectBusy(p.id)) return fail(409, 'project_busy', 'A task in this project is still running. Move it when the task finishes.');
		p.node_id = body.node_id ?? null;
	}
	p.updated_at = new Date().toISOString();
	save();
	return json(200, { project: strip(p) });
};
route('PUT', '/api/projects/([^/]+)', true, updateProjectRoute);
route('PATCH', '/api/projects/([^/]+)', true, updateProjectRoute);
route('DELETE', '/api/projects/([^/]+)', true, ({ uid, m }) => {
	if (!S.projects.some((x) => x.id === m[1] && x.user_id === uid)) return fail(404, 'not_found', 'Project not found.');
	S.projects = S.projects.filter((x) => x.id !== m[1]);
	for (const t of S.threads) if (t.project_id === m[1]) t.project_id = null;
	save();
	return json(204);
});

route('GET', '/api/threads', true, ({ uid }) =>
	json(200, { threads: mine(S.threads, uid).map(strip).sort((a, b) => Number(b.updated_at) - Number(a.updated_at)) })
);
route('POST', '/api/threads', true, ({ uid, body }) => {
	if (body.node_id && !node(uid, body.node_id)) return fail(400, 'unknown_node', 'Pick a server for this chat.');
	if (body.project_id && !mine(S.projects, uid).some((p) => p.id === body.project_id))
		return fail(400, 'unknown_project', 'That project no longer exists.');
	const now = Date.now();
	const t: Owned<Thread> = {
		id: rid('thr'), user_id: uid, title: body.title || 'New chat', node_id: body.node_id ?? null,
		project_id: body.project_id ?? null, created_at: now, updated_at: now
	};
	S.threads.push(t);
	save();
	return json(201, { thread: strip(t) });
});
route('DELETE', '/api/threads/([^/]+)', true, ({ uid, m }) => {
	S.threads = S.threads.filter((x) => !(x.id === m[1] && x.user_id === uid));
	S.messages = S.messages.filter((x) => x.thread_id !== m[1]);
	save();
	return json(204);
});
route('GET', '/api/threads/([^/]+)/messages', true, ({ uid, m }) => {
	const t = S.threads.find((x) => x.id === m[1] && x.user_id === uid);
	if (!t) return fail(404, 'not_found', 'Chat not found.');
	return json(200, { messages: S.messages.filter((x) => x.thread_id === t.id).map(strip) });
});
route('POST', '/api/threads/([^/]+)/messages', true, ({ uid, body, m }) => {
	sendLog.push({ thread_id: m[1], ...body });
	const t = S.threads.find((x) => x.id === m[1] && x.user_id === uid);
	if (!t) return fail(404, 'not_found', 'Chat not found.');
	const content = String(body.content ?? '').trim();
	if (!content) return fail(400, 'empty_message', 'Write something first.');
	// like the hub: bypass on the message is saved on the chat before its run starts
	if (typeof body.bypass === 'boolean') missionsMock.setBypass(uid, t.id, body.bypass);
	const proj = t.project_id ? S.projects.find((p) => p.id === t.project_id) : undefined;
	const choice = !body.node_id || body.node_id === 'auto' ? 'auto' : String(body.node_id);
	let n: Owned<SynusNode> | undefined;
	let cloud = false;
	const hubKey = (body.model_secret_id ? S.secrets.filter((x) => x.id === body.model_secret_id) : mine(S.secrets, uid)).find(
		(x) => x.user_id === uid && x.kind === 'model' && isHub(x)
	);
	// like the hub: a message sent while this chat's task runs joins that task (steer), whatever its server is doing now
	const busy = S.tasks.find((x) => x.thread_id === t.id && ['running', 'waiting', 'queued'].includes(x.status));
	// a chat that already ran on a server stays on it (the cloud is never remembered on a chat)
	const threadNode = t.node_id && t.node_id !== 'cloud' ? node(uid, t.node_id) : undefined;
	// 409 no_server_ready: the chosen server cannot take it now; the user decides (cloud this time / wait)
	const notReady = (s: Owned<SynusNode>) => {
		const reason = nodeNotReady(s);
		return reason
			? fail(409, 'no_server_ready', `Your server ${s.name} is not ready.`, { node_id: s.id, node_name: s.name, reason, cloud_available: mine(S.secrets, uid).some((x) => x.kind === 'model' && isHub(x)) })
			: null;
	};
	if (busy) {
		// handled below
	} else if (choice === 'cloud') {
		if (!hubKey) return fail(409, 'no_server_available', 'Add a model key stored on Synus to use Synus cloud.');
		cloud = true;
	} else if (choice === 'auto') {
		// like the hub: the project's pinned server first, then the chat's own server, else the best available one
		const pinned = proj?.node_id ? node(uid, proj.node_id) : threadNode;
		if (proj?.node_id || threadNode) {
			n = pinned;
			if (!n) return fail(409, 'no_server_available', 'This chat\'s server was removed. Connect a server or use Synus cloud.');
			const bad = notReady(n);
			if (bad) return bad;
		} else {
			n = bestNode(uid);
			if (!n) {
				if (!hubKey) return fail(409, 'no_server_available', 'No server is available. Connect a server in Settings → Servers.');
				cloud = true; // no usable server: run on Synus cloud with the key stored on Synus
			}
		}
	} else {
		n = node(uid, choice);
		if (!n) return fail(400, 'unknown_node', 'That server does not exist.');
		const bad = notReady(n);
		if (bad) return bad;
	}
	if (proj && !proj.node_id && n) {
		proj.node_id = n.id; // "Auto" projects are pinned when their first task starts
		proj.updated_at = new Date().toISOString();
	}
	if (busy) {
		t.updated_at = Date.now();
		const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, task_id: busy.id, created_at: Date.now() };
		S.messages.push(msg);
		inboxes.set(busy.id, [...(inboxes.get(busy.id) ?? []), content]);
		save();
		emit(uid, 'message', strip(msg), t.id);
		if (body.keep_working === true) missionsMock.keep(uid, t.id, content);
		return json(202, { message: strip(msg), task: strip(busy) });
	}
	if (!cloud) t.node_id = n?.id ?? null;
	if (t.title === 'New chat') t.title = content.slice(0, 48);
	t.updated_at = Date.now();
	const msg: Owned<Message> = { id: rid('msg'), user_id: uid, thread_id: t.id, role: 'user', content, created_at: Date.now() };
	const task: Owned<Task> = {
		id: rid('tsk'), user_id: uid, thread_id: t.id, node_id: cloud ? 'cloud' : (n?.id ?? ''), title: content.slice(0, 80),
		status: 'queued', mode: body.mode ?? 'fast', model: body.model || 'mock-model',
		started_at: Date.now(), finished_at: null, steps_done: 0
	};
	if (body.model === 'auto') {
		// "Auto model": the hub picks one of the keys stored on Synus; the task shows which
		const meta = (hubKey?.meta ?? {}) as { default_model?: string };
		task.model = meta.default_model || (hubKey ? hubModelLists.get(hubKey.id)?.[0] : undefined) || 'mock-model';
		task.auto = true;
	}
	msg.task_id = task.id;
	S.messages.push(msg);
	S.tasks.push(task);
	save();
	emit(uid, 'message', strip(msg), t.id);
	emit(uid, 'task_update', strip(task), t.id);
	// "Keep working": the message is the mission's goal; cycles start once this task ends
	if (body.keep_working === true) missionsMock.keep(uid, t.id, content);
	// one running task per project: later ones queue until the project is free
	void (async () => {
		while (proj && !cloud && projectBusy(proj.id, task.id)) await sleep(300);
		if (cloud) await runCloudTask(uid, task, content, hubKey?.id ?? '');
		else await runTask(uid, task, content);
	})();
	return json(202, { message: strip(msg), task: strip(task) });
});
// ---- files ----
const fileData = new Map<string, Blob>();
/** A small generated PNG (a gradient) that stands in for image files whose bytes the mock does not hold. */
async function mockPng(): Promise<Blob> {
	if (typeof document !== 'undefined') {
		const c = document.createElement('canvas');
		c.width = 480;
		c.height = 300;
		const g = c.getContext('2d');
		if (g) {
			const grad = g.createLinearGradient(0, 0, 480, 300);
			grad.addColorStop(0, '#6d5efc');
			grad.addColorStop(1, '#34d3a1');
			g.fillStyle = grad;
			g.fillRect(0, 0, 480, 300);
			const out = await new Promise<Blob | null>((res) => c.toBlob(res, 'image/png'));
			if (out) return out;
		}
	}
	// 1x1 PNG when there is no canvas
	const bin = atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==');
	return new Blob([Uint8Array.from(bin, (ch) => ch.charCodeAt(0))], { type: 'image/png' });
}
const FILE_MAX = 20 * 1024 * 1024;
const FILE_QUOTA = 500 * 1024 * 1024;
route('GET', '/api/files', true, ({ uid, q }) => {
	const tid = q.get('thread_id');
	return json(200, { files: mine(S.files, uid).filter((f) => !tid || f.thread_id === tid).map(strip) });
});
route('POST', '/api/files', true, ({ uid, form }) => {
	const f = form?.get('file');
	if (!(f instanceof File)) return fail(400, 'invalid_request', 'Attach a file.');
	if (f.size > FILE_MAX) return fail(413, 'file_too_large', 'Files can be up to 20 MB.');
	const used = mine(S.files, uid).reduce((n, x) => n + x.size, 0);
	if (used + f.size > FILE_QUOTA) return fail(413, 'quota_exceeded', 'You have used all of your file storage.');
	const threadId = form?.get('thread_id');
	const file: Owned<FileInfo> = {
		id: rid('fil'), user_id: uid, name: f.name || 'file', mime: f.type || 'application/octet-stream', size: f.size,
		created_at: new Date().toISOString(), ...(typeof threadId === 'string' && threadId ? { thread_id: threadId } : {})
	};
	fileData.set(file.id, f);
	S.files.push(file);
	save();
	return json(201, { file: strip(file) });
});
route('GET', '/api/files/([^/]+)/download', true, async ({ uid, m }) => {
	const f = S.files.find((x) => x.id === m[1] && x.user_id === uid);
	if (!f) return fail(404, 'not_found', 'File not found.');
	const isImg = /^image\/(png|jpeg|gif|webp)/.test(f.mime) || /\.(png|jpe?g|gif|webp)$/i.test(f.name);
	const blob = fileData.get(f.id) ?? (isImg ? await mockPng() : null) ?? new Blob(['(The mock server keeps file contents in memory only, so this was lost on reload.)'], { type: 'text/plain' });
	return new Response(blob, {
		status: 200,
		headers: { 'Content-Type': f.mime, 'Content-Disposition': `attachment; filename="${f.name.replace(/"/g, '')}"` }
	});
});
route('DELETE', '/api/files/([^/]+)', true, ({ uid, m }) => {
	if (!S.files.some((x) => x.id === m[1] && x.user_id === uid)) return fail(404, 'not_found', 'File not found.');
	S.files = S.files.filter((x) => x.id !== m[1]);
	fileData.delete(m[1] as string);
	save();
	return json(204);
});

route('GET', '/api/tasks', true, ({ uid, q }) => {
	const st = q.get('status');
	return json(200, { tasks: mine(S.tasks, uid).filter((t) => !st || t.status === st).map(strip) });
});
route('POST', '/api/tasks/([^/]+)/stop', true, ({ m }) => {
	const c = ctxs.get(m[1] as string);
	if (c) {
		c.stopped = true;
		c.wake?.();
	}
	return json(202);
});
/** every body POSTed to /api/tasks/{id}/respond, for tests to check the wire shape */
const respondLog: Record<string, unknown>[] = [];
route('POST', '/api/tasks/([^/]+)/respond', true, ({ body, m }) => {
	const c = ctxs.get(m[1] as string);
	if (!c) return fail(409, 'not_waiting', 'This task is no longer waiting for you.');
	respondLog.push({ task_id: m[1], ...body });
	if (c.pendingId && body.approval_id !== c.pendingId) return fail(409, 'not_waiting', 'That approval is no longer waiting for you.');
	if (body.decision === 'answer') {
		if (!String(body.text ?? '').trim()) return fail(400, 'invalid_request', 'Write an answer first.');
		c.answer = String(body.text);
		c.decision = 'approve';
	} else {
		if (body.decision !== 'approve' && body.decision !== 'deny') return fail(400, 'invalid_request', 'decision must be approve, deny or answer.');
		const choice = String(body.choice ?? (body.decision === 'deny' ? 'deny' : 'once'));
		if (c.privileged && (choice === 'session' || choice === 'always')) return fail(400, 'invalid_choice', 'A system change can only be approved once.');
		c.choice = choice;
		c.decision = body.decision === 'approve' ? 'approve' : 'deny';
	}
	c.wake?.();
	return json(202);
});


// ---- connectors (v3.2): fake OAuth (instant success), remote MCP servers, catalog ----
// Like the hub, tokens and keys are never kept: only metadata. Google is "configured" in the mock,
// GitHub is not (so the UI's "Not configured on this Synus yet" state is visible).
// The real catalog (connectors-catalog/catalog.json at the repo root). A glob (not a plain import) so a
// checkout that only has web-panel/ (the Docker build) still builds; the mock then has an empty catalog.
const catalogFiles = import.meta.glob('../../../../connectors-catalog/catalog.json', {
	eager: true,
	import: 'default'
}) as Record<string, { connectors?: CatalogEntry[] }>;
const MOCK_CATALOG: CatalogEntry[] = Object.values(catalogFiles)[0]?.connectors ?? [];
// which providers the "hub" has OAuth credentials for; kept across reloads so a test can flip it
const ENABLED_KEY = 'synus.mock.connectors';
const connectorsEnabled: Record<string, boolean> = (() => {
	const base: Record<string, boolean> = { google: true, github: false };
	try {
		return { ...base, ...(JSON.parse(localStorage.getItem(ENABLED_KEY) ?? '{}') as Record<string, boolean>) };
	} catch {
		return base;
	}
})();
const GOOGLE_SCOPES = ['gmail.read', 'gmail.draft', 'gmail.send', 'calendar.read', 'calendar.events', 'drive.read', 'drive.upload'];
const TOOLS_BY_TYPE: Record<string, string[]> = {
	google: ['gmail_search', 'gmail_read', 'gmail_draft', 'gmail_send', 'calendar_list', 'calendar_create_event', 'calendar_update_event', 'drive_search', 'drive_read', 'drive_upload'],
	github: ['github_search', 'github_read', 'github_create_issue', 'github_comment']
};
const pubConnector = (c: Owned<Connector>) => {
	const out = strip(c);
	const pk = mockPrivate.get(c.id);
	return {
		...out,
		tool_count: (out.tools ?? []).length,
		private: !!pk,
		...(pk && pk.until * 1000 > Date.now() ? { unlocked_until: pk.until } : {})
	};
};
// private (zero-knowledge) mode, in memory like the rest of the mock: connector id -> key and lease end (unix s)
const mockPrivate = new Map<string, { key: string; until: number }>();
const unreachable = (url: string) => /unreachable|down\.|offline/i.test(url);

function addConnector(uid: string, c: Omit<Connector, 'id' | 'created_at' | 'status'>): Owned<Connector> {
	const row: Owned<Connector> = { id: rid('con'), user_id: uid, status: 'connected', created_at: new Date().toISOString(), ...c };
	S.connectors.push(row);
	save();
	return row;
}

route('GET', '/api/connectors', true, ({ uid }) =>
	json(200, {
		connectors: mine(S.connectors, uid).map(pubConnector),
		available: [
			{ type: 'google', enabled: connectorsEnabled.google, scopes_available: GOOGLE_SCOPES },
			{ type: 'github', enabled: connectorsEnabled.github, scopes_available: ['repo', 'issues'] },
			{ type: 'mcp', enabled: true }
		]
	})
);
route('GET', '/api/connectors/catalog', true, () => json(200, { version: 1, catalog: MOCK_CATALOG }));
route('POST', '/api/connectors/catalog/([^/]+)/connect', true, ({ uid, body, m }) => {
	const entry = MOCK_CATALOG.find((x) => x.id === m[1]);
	if (!entry) return fail(404, 'not_found', 'Unknown connector.');
	if (entry.kind === 'node_local') {
		const nodeId = String(body.node_id ?? '');
		if (!nodeId) return fail(400, 'node_required', 'Choose the server this connector should run on.');
		if (S.connectors.some((c) => c.user_id === uid && c.catalog_id === entry.id && c.node_id === nodeId))
			return fail(409, 'already_connected', `${entry.name} is already connected to that server.`);
		const row = addConnector(uid, { type: 'node_mcp', label: entry.name, scopes: [], catalog_id: entry.id, node_id: nodeId });
		return json(201, { connector: pubConnector(row) });
	}
	if (S.connectors.some((c) => c.user_id === uid && c.catalog_id === entry.id))
		return fail(409, 'already_connected', `${entry.name} is already connected.`);
	const params = (body.params && typeof body.params === 'object' ? body.params : {}) as Record<string, unknown>;
	for (const name of urlPlaceholders(entry)) {
		const v = String(params[name] ?? '').trim();
		if (!v || /[\s<>{}]/.test(v)) return fail(400, 'invalid_param', `Enter a valid value for ${name}.`);
	}
	if (entry.kind === 'remote_key') {
		const secret = String(body.secret ?? '').trim();
		if (!secret) return fail(400, 'missing_key', `Enter your ${entry.key_label ?? 'API key'}.`);
		if (badKey(secret)) return fail(400, 'connector_unreachable', `${entry.name} rejected this key.`);
	}
	const row = addConnector(uid, {
		type: 'mcp',
		label: entry.name,
		scopes: [],
		account: entry.kind === 'remote_oauth' ? 'you@example.com' : '',
		tools: ['search', 'read', 'create'].map((t) => `${entry.id}__${t}`),
		catalog_id: entry.id
	});
	if (entry.kind === 'remote_oauth') return json(200, { auth_url: `/settings/connectors?connected=${encodeURIComponent(entry.id)}` });
	return json(201, { connector: pubConnector(row) });
});
route('POST', '/api/connectors/mcp', true, ({ uid, body }) => {
	const label = String(body.label ?? '').trim();
	const url = String(body.url ?? '').trim();
	const auth = String(body.auth ?? 'none');
	if (!label) return fail(400, 'invalid_label', 'Give this server a name.');
	if (!/^https:\/\/[^/\s]+/i.test(url)) return fail(400, 'invalid_url', 'The server URL must start with https://.');
	if (!['none', 'bearer', 'header', 'oauth'].includes(auth)) return fail(400, 'invalid_auth', 'Unknown auth type.');
	if ((auth === 'bearer' || auth === 'header') && !String(body.secret ?? '').trim()) return fail(400, 'missing_key', 'Enter the key or token.');
	if (S.connectors.some((c) => c.user_id === uid && c.label === label)) return fail(409, 'duplicate_label', 'You already have a connector with that name.');
	if (unreachable(url)) return fail(502, 'connector_unreachable', 'Could not reach that server. Check the URL and try again.');
	const row = addConnector(uid, {
		type: 'mcp',
		label,
		scopes: [],
		account: auth === 'oauth' ? 'you@example.com' : '',
		tools: ['list', 'get', 'create'].map((t) => `${label}__${t}`)
	});
	// the real hub redirects to the server's sign-in; the mock "signs in" instantly
	if (auth === 'oauth') return json(200, { auth_url: `/settings/connectors?connected=mcp` });
	return json(201, { connector: pubConnector(row) });
});
route('POST', '/api/connectors/([^/]+)/start', true, ({ uid, body, m }) => {
	const type = m[1] as string;
	if (type !== 'google' && type !== 'github') return fail(404, 'not_found', 'Unknown connector type.');
	if (!connectorsEnabled[type]) return fail(409, 'not_configured', 'This connector is not configured on this Synus yet.');
	const scopes: string[] = Array.isArray(body.scopes) && body.scopes.length ? body.scopes : type === 'google' ? GOOGLE_SCOPES.filter((x) => !x.endsWith('send')) : ['repo'];
	// the real hub redirects to the provider; the mock "signs in" instantly
	addConnector(uid, {
		type,
		label: String(body.label ?? '').trim() || (type === 'google' ? 'Google' : 'GitHub'),
		account: type === 'google' ? 'you@gmail.example' : 'octo-you',
		scopes,
		tools: TOOLS_BY_TYPE[type] ?? []
	});
	return json(200, { auth_url: `/settings/connectors?connected=${type}` });
});
route('POST', '/api/connectors/([^/]+)/test', true, ({ uid, m }) => {
	const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
	if (!c) return fail(404, 'not_found', 'Connector not found.');
	if (c.status !== 'connected') return json(200, { ok: false, error: 'Sign in again to use this connector.' });
	return json(200, { ok: true, tools: c.tools ?? [] });
});
route('PATCH', '/api/connectors/([^/]+)', true, ({ uid, body, m }) => {
	const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
	if (!c) return fail(404, 'connector_not_found', 'Connector not found.');
	if (c.type !== 'mcp') return fail(400, 'read_only_unsupported', 'Read-only mode is only available for MCP connectors.');
	const on = !!(body as { read_only?: boolean } | undefined)?.read_only;
	c.scopes = (c.scopes ?? []).filter((s) => s !== 'read_only');
	if (on) c.scopes.push('read_only');
	save();
	return json(200, pubConnector(c));
});
route('DELETE', '/api/connectors/([^/]+)', true, ({ uid, m }) => {
	const i = S.connectors.findIndex((x) => x.id === m[1] && x.user_id === uid);
	if (i < 0) return fail(404, 'not_found', 'Connector not found.');
	S.connectors.splice(i, 1);
	save();
	return json(204);
});

// synus-keyd: the activity log and private mode (sentences like "Gmail used by server vps-3 for send_email at 14:02")
function mockUse(uid: string, only: string) {
	const now = Math.floor(Date.now() / 1000);
	return mine(S.connectors, uid)
		.filter((c) => !only || c.id === only)
		.flatMap((c) => [
			{ at: now - 180, connector_id: c.id, connector_type: c.type, connector: c.label, node_id: 'node-demo', node_name: 'vps-3', tool: c.type === 'google' ? 'gmail_send' : 'search', purpose: 'mcp_call', ok: true },
			{ at: now - 3600, connector_id: c.id, connector_type: c.type, connector: c.label, node_id: '', tool: c.type === 'google' ? 'gmail_search' : 'search', purpose: 'mcp_call', ok: true }
		]);
}
route('GET', '/api/connectors/audit', true, ({ uid }) => json(200, { entries: mockUse(uid, '') }));
route('GET', '/api/connectors/([^/]+)/usage', true, ({ uid, m }) => json(200, { entries: mockUse(uid, m[1]!) }));
route('POST', '/api/connectors/([^/]+)/private', true, ({ uid, body, m }) => {
	const c = S.connectors.find((x) => x.id === m[1] && x.user_id === uid);
	if (!c) return fail(404, 'connector_not_found', 'Connector not found.');
	const until = Math.floor(Date.now() / 1000) + 900;
	mockPrivate.set(c.id, { key: String(body.key ?? ''), until });
	return json(200, { private: true, unlocked_until: until });
});
route('DELETE', '/api/connectors/([^/]+)/private', true, ({ m }) => {
	mockPrivate.delete(m[1]!);
	return json(200, { private: false });
});
route('POST', '/api/connectors/([^/]+)/unlock', true, ({ body, m }) => {
	const p = mockPrivate.get(m[1]!);
	if (!p) return fail(409, 'private_mode_state', 'This connector is not in private mode.');
	if (p.key !== String(body.key ?? '')) return fail(403, 'wrong_key', 'That key does not open this connector.');
	p.until = Math.floor(Date.now() / 1000) + 900;
	return json(200, { unlocked_until: p.until });
});
route('DELETE', '/api/connectors/([^/]+)/unlock', true, ({ m }) => {
	const p = mockPrivate.get(m[1]!);
	if (p) p.until = 0;
	return json(200, { unlocked_until: 0 });
});

route('GET', '/api/schedules', true, ({ uid }) => json(200, { schedules: mine(S.schedules, uid).map(strip) }));
route('POST', '/api/schedules/([^/]+)/(enable|disable)', true, ({ uid, m }) => {
	const s = S.schedules.find((x) => x.id === m[1] && x.user_id === uid);
	if (!s) return fail(404, 'not_found', 'Schedule not found.');
	s.enabled = m[2] === 'enable';
	s.next_run = s.enabled ? Date.now() + 3 * 3600_000 : null;
	save();
	return json(202);
});
route('GET', '/api/rules', true, ({ uid }) => json(200, { rules: S.rules[uid] ?? [] }));
route('PUT', '/api/rules', true, ({ uid, body }) => {
	S.rules[uid] = body.rules ?? [];
	save();
	return json(200, { rules: S.rules[uid] });
});

// ---- account & sessions ----
const iso = (t: number) => new Date(t).toISOString();
route('GET', '/api/sessions', true, ({ uid, sid }) =>
	json(200, {
		sessions: S.sessions
			.filter((x) => x.user_id === uid)
			.sort((x, y) => y.last_seen_at - x.last_seen_at)
			.map((x) => ({
				id: x.id,
				created_at: iso(x.created_at),
				last_seen_at: iso(x.last_seen_at),
				user_agent: x.user_agent,
				current: x.id === sid
			}))
	})
);
route('DELETE', '/api/sessions/([^/]+)', true, ({ uid, sid, m }) => {
	const x = S.sessions.find((y) => y.id === m[1] && y.user_id === uid);
	if (!x) return fail(404, 'not_found', 'Session not found.');
	S.sessions = S.sessions.filter((y) => y !== x);
	if (x.id === sid) clearCookie();
	save();
	return json(204);
});
route('POST', '/api/account/password', true, async ({ uid, sid, body }) => {
	const u = S.users.find((x) => x.id === uid);
	if (!u) return fail(401, 'unauthorized', 'Please log in.');
	if (!(await verifyPassword(String(body.current_password ?? ''), u.password_hash)))
		return fail(403, 'invalid_password', 'Your current password is incorrect.');
	const next = String(body.new_password ?? '');
	if (next.length < 8 || next.length > 72) return fail(400, 'weak_password', 'New password must be at least 8 characters.');
	u.password_hash = await hashPassword(next);
	const before = S.sessions.length;
	S.sessions = S.sessions.filter((x) => x.user_id !== uid || x.id === sid);
	save();
	return json(200, { revoked_sessions: before - S.sessions.length });
});
route('DELETE', '/api/account', true, async ({ uid, body }) => {
	const u = S.users.find((x) => x.id === uid);
	if (!u) return fail(401, 'unauthorized', 'Please log in.');
	if (!(await verifyPassword(String(body.password ?? ''), u.password_hash)))
		return fail(403, 'invalid_password', 'That password is incorrect.');
	S.users = S.users.filter((x) => x.id !== uid);
	S.sessions = S.sessions.filter((x) => x.user_id !== uid);
	S.nodes = S.nodes.filter((x) => x.user_id !== uid);
	S.secrets = S.secrets.filter((x) => x.user_id !== uid);
	const tids = new Set(S.threads.filter((x) => x.user_id === uid).map((x) => x.id));
	S.threads = S.threads.filter((x) => x.user_id !== uid);
	S.projects = S.projects.filter((x) => x.user_id !== uid);
	S.messages = S.messages.filter((x) => !tids.has(x.thread_id));
	S.tasks = S.tasks.filter((x) => x.user_id !== uid);
	S.files = S.files.filter((x) => x.user_id !== uid);
	S.schedules = S.schedules.filter((x) => x.user_id !== uid);
	delete S.rules[uid];
	delete S.agents[uid];
	clearCookie();
	save();
	return json(204);
});
route('GET', '/api/announcements', true, () => json(200, { announcements: S.announcements.filter((x) => x.active) }));

// ---- admin: account metadata and counts only (no secrets, chats or tokens) ----
const isAdmin = (uid: string) => !!S.users.find((x) => x.id === uid)?.is_admin;
const forbidden = () => fail(403, 'forbidden', 'Admins only.');
route('GET', '/api/admin/stats', true, ({ uid }) => {
	if (!isAdmin(uid)) return forbidden();
	const midnight = new Date();
	midnight.setUTCHours(0, 0, 0, 0);
	return json(200, {
		users: S.users.length,
		suspended_users: S.users.filter((x) => x.suspended).length,
		nodes: { online: S.nodes.filter((n) => n.status === 'online').length, total: S.nodes.length },
		tasks_today: S.tasks.filter((t) => Number(t.started_at) >= midnight.getTime()).length
	});
});
route('GET', '/api/admin/users', true, ({ uid, q }) => {
	if (!isAdmin(uid)) return forbidden();
	const needle = (q.get('q') ?? '').trim().toLowerCase();
	const users = S.users.filter((u) => !needle || u.email.toLowerCase().includes(needle) || u.name.toLowerCase().includes(needle));
	return json(200, { users: users.map(adminUser), total: users.length });
});
route('POST', '/api/admin/users/([^/]+)/(suspend|unsuspend)', true, ({ uid, m }) => {
	if (!isAdmin(uid)) return forbidden();
	const u = S.users.find((x) => x.id === m[1]);
	if (!u) return fail(404, 'not_found', 'User not found.');
	if (m[2] === 'suspend') {
		if (u.is_admin) return fail(409, 'cannot_suspend_admin', 'Admins cannot be suspended.');
		u.suspended = true;
		S.sessions = S.sessions.filter((x) => x.user_id !== u.id);
	} else u.suspended = false;
	save();
	return json(200, adminUser(u));
});

function checkAnnouncement(b: Record<string, any>, partial: boolean): Response | null {
	if (!partial || 'title' in b) {
		const t = String(b.title ?? '').trim();
		if (t.length < 1 || t.length > 120) return fail(400, 'invalid_title', 'Title must be 1-120 characters.');
	}
	if ('body' in b && String(b.body ?? '').length > 4000) return fail(400, 'invalid_body', 'Body must be at most 4000 characters.');
	if ('level' in b && b.level !== 'info' && b.level !== 'warn') return fail(400, 'invalid_level', 'Level must be info or warn.');
	return null;
}
route('GET', '/api/admin/announcements', true, ({ uid }) => {
	if (!isAdmin(uid)) return forbidden();
	return json(200, { announcements: [...S.announcements].sort((x, y) => Date.parse(y.created_at as string) - Date.parse(x.created_at as string)) });
});
route('POST', '/api/admin/announcements', true, ({ uid, body }) => {
	if (!isAdmin(uid)) return forbidden();
	const bad = checkAnnouncement(body, false);
	if (bad) return bad;
	const now = new Date().toISOString();
	const a: Announcement = {
		id: rid('ann'),
		title: String(body.title).trim(),
		body: String(body.body ?? ''),
		level: body.level === 'warn' ? 'warn' : 'info',
		active: body.active !== false,
		created_at: now,
		updated_at: now
	};
	S.announcements.push(a);
	save();
	return json(201, a);
});
route('PUT', '/api/admin/announcements/([^/]+)', true, ({ uid, body, m }) => {
	if (!isAdmin(uid)) return forbidden();
	const a = S.announcements.find((x) => x.id === m[1]);
	if (!a) return fail(404, 'not_found', 'Announcement not found.');
	const bad = checkAnnouncement(body, true);
	if (bad) return bad;
	if ('title' in body) a.title = String(body.title).trim();
	if ('body' in body) a.body = String(body.body ?? '');
	if ('level' in body) a.level = body.level;
	if ('active' in body) a.active = !!body.active;
	a.updated_at = new Date().toISOString();
	save();
	return json(200, a);
});
route('DELETE', '/api/admin/announcements/([^/]+)', true, ({ uid, m }) => {
	if (!isAdmin(uid)) return forbidden();
	if (!S.announcements.some((x) => x.id === m[1])) return fail(404, 'not_found', 'Announcement not found.');
	S.announcements = S.announcements.filter((x) => x.id !== m[1]);
	save();
	return json(204);
});

// ---- admin: hub releases (rollback / pin). In-memory; resets on reload. ----
{
	const day = 86400;
	const now = Math.floor(Date.now() / 1000);
	const mk = (a: string, l: string, ago: number) => ({ id: a + '__' + l, agent_version: a, link_version: l, added_at: now - ago * day });
	const rel = [mk('0.1.2', '0.1.2', 1), mk('0.1.1', '0.1.1', 8), mk('0.1.0', '0.1.0', 20)];
	let activeId = rel[0]!.id;
	const view = () => rel.map((r, i) => ({ ...r, ...(i === 0 ? { latest: true } : {}), ...(r.id === activeId ? { active: true } : {}) }));
	route('GET', '/api/admin/releases', true, ({ uid }) => (isAdmin(uid) ? json(200, { releases: view() }) : forbidden()));
	route('POST', '/api/admin/releases/rollback', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		const prev = rel[rel.findIndex((r) => r.id === activeId) + 1];
		if (!prev) return fail(409, 'no_previous', 'there is no earlier release to roll back to');
		activeId = prev.id;
		return json(200, { release: view().find((r) => r.id === activeId) });
	});
	route('POST', '/api/admin/releases/pin', true, ({ uid, body }) => {
		if (!isAdmin(uid)) return forbidden();
		const id = (body as { id?: string } | undefined)?.id;
		if (!rel.some((r) => r.id === id)) return fail(404, 'release_not_found', 'no such archived release');
		activeId = id as string;
		return json(200, { release: view().find((r) => r.id === activeId) });
	});
	route('DELETE', '/api/admin/releases/pin', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		activeId = rel[0]!.id;
		return json(200, { ok: true });
	});
	// Staged rollout: canary first, pause on failure (resume / skip).
	const ro = { enabled: true, release_id: rel[0]!.id, phase: 'canary', soak_seconds: 900, canary_nodes: [] as string[], canaries: [] as string[], healthy: {} as Record<string, number> } as Record<string, any>;
	route('GET', '/api/admin/releases/rollout', true, ({ uid }) => (isAdmin(uid) ? json(200, { rollout: ro }) : forbidden()));
	route('PUT', '/api/admin/releases/rollout', true, ({ uid, body }) => {
		if (!isAdmin(uid)) return forbidden();
		const b = (body ?? {}) as { soak_minutes?: number; canary_nodes?: string[] };
		if (b.soak_minutes && b.soak_minutes > 0) ro.soak_seconds = Math.floor(b.soak_minutes) * 60;
		ro.canary_nodes = b.canary_nodes ?? [];
		return json(200, { rollout: ro });
	});
	route('POST', '/api/admin/releases/rollout/resume', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		if (ro.phase !== 'paused') return fail(409, 'nothing_to_do', 'the release is not waiting on a canary');
		ro.phase = 'canary';
		ro.paused_reason = '';
		return json(200, { rollout: ro });
	});
	route('POST', '/api/admin/releases/rollout/skip', true, ({ uid }) => {
		if (!isAdmin(uid)) return forbidden();
		if (ro.phase === 'open') return fail(409, 'nothing_to_do', 'the release is not waiting on a canary');
		ro.phase = 'open';
		ro.paused_reason = '';
		return json(200, { rollout: ro });
	});
}

export async function mockFetch(input: string, init: RequestInit = {}): Promise<Response> {
	await sleep(60 + Math.random() * 120);
	const url = new URL(input, location.origin);
	const method = (init.method ?? 'GET').toUpperCase();
	const headers = new Headers(init.headers as HeadersInit | undefined);
	// Cookie auth only: the session comes from the synus_session cookie.
	const auth = await authenticate();
	let body: Record<string, any> = {};
	const form = init.body instanceof FormData ? init.body : undefined;
	if (typeof init.body === 'string') {
		try {
			body = JSON.parse(init.body);
		} catch {
			return fail(400, 'invalid_json', 'Malformed request body.');
		}
	}
	for (const r of routes) {
		if (r.method !== method) continue;
		const m = url.pathname.match(r.re);
		if (!m) continue;
		if (r.auth) {
			if (!auth) return fail(401, 'unauthorized', 'Please log in.');
			if (auth.user.suspended) return fail(403, 'account_suspended', 'This account has been suspended.');
			// like the hub: cookie-authenticated mutations must carry the CSRF header
			if (method !== 'GET' && method !== 'HEAD' && headers.get('x-synus-csrf') !== '1')
				return fail(403, 'csrf_rejected', 'Missing CSRF header.');
			auth.session.last_seen_at = Date.now();
		}
		return r.h({ uid: auth?.user.id ?? '', sid: auth?.session.id ?? '', body, ...(form ? { form } : {}), m, q: url.searchParams });
	}
	return fail(404, 'not_found', `No route for ${method} ${url.pathname}`);
}

// ---- test hooks (mock mode only; used by the e2e tests) ----
if (typeof window !== 'undefined') {
	(window as unknown as { __synusMock: unknown }).__synusMock = {
		nodes: () => S.nodes.map((n) => ({ id: n.id, name: n.name, status: n.status, pubkey: n.pubkey })),
		/** the hub starts reporting a different public key for this node */
		async rotateNodeKey(nodeId: string) {
			const n = S.nodes.find((x) => x.id === nodeId);
			if (!n) throw new Error('no such node');
			const k = await mockNodeKeys(`rotated-${nodeId}-${Date.now()}`);
			keyCache.set(nodeId, k);
			n.pubkey = k.publicKeyB64;
			n.pubkey_fingerprint = await pubkeyFingerprint(k.publicKeyB64);
			save();
			emit(n.user_id, 'node_status', { node: nodeOut(n) });
		},
		setAdmin(email: string, flag: boolean) {
			const u = S.users.find((x) => x.email === email);
			if (!u) throw new Error('no such user');
			u.is_admin = flag;
			save();
		},
		async addUser(email: string, name: string) {
			S.users.push({
				id: rid('usr'),
				email,
				name,
				password_hash: await hashPassword('password-for-' + name),
				created_at: new Date().toISOString(),
				is_admin: false,
				suspended: false
			});
			save();
		},
		/** a second logged-in device for the current user */
		async addSession(userAgent: string) {
			const a = await authenticate();
			if (!a) throw new Error('not logged in');
			const t = Date.now() - 3600_000;
			S.sessions.push({
				id: rid('ses'),
				user_id: a.user.id,
				token_hash: await sha256Hex(rid('othertoken')),
				created_at: t,
				last_seen_at: t,
				user_agent: userAgent
			});
			save();
		},
		/** the last opened envelope for a secret id, with the value redacted */
		openedEnvelope: (secretId: string) => envelopeLog[secretId] ?? null,
		/** shortcut for e2e: give the current user an online node, a model key and an agent name */
		async fastOnboard() {
			const a = await authenticate();
			if (!a) throw new Error('not logged in');
			const uid = a.user.id;
			const id = rid('node');
			const k = await keysFor(id);
			S.nodes.push({
				id,
				user_id: uid,
				name: 'Fast VPS',
				host: '203.0.113.99',
				port: 22,
				status: 'online',
				host_fingerprint: fingerprint(),
				pubkey: k.publicKeyB64,
				pubkey_fingerprint: await pubkeyFingerprint(k.publicKeyB64),
				agent_version: '0.1.0',
				resources: null,
				last_seen: Date.now(),
				created_at: new Date().toISOString()
			});
			const now = new Date().toISOString();
			S.secrets.push({ id: rid('sec'), user_id: uid, kind: 'model', label: 'Seeded', meta: { provider: 'openai', default_model: 'gpt-4.1' }, nodes: [id], created_at: now, updated_at: now });
			S.agents[uid] = { name: 'Seed', avatar: { shape: 'orb', color: '#2f7bff' } };
			save();
		},
		/** add another online server (with resources) that holds the user's model keys */
		async addNode(name: string, cpuPct = 10) {
			const a = await authenticate();
			if (!a) throw new Error('not logged in');
			const uid = a.user.id;
			const id = rid('node');
			const k = await keysFor(id);
			S.nodes.push({
				id, user_id: uid, name, host: `203.0.113.${10 + S.nodes.length}`, port: 22, status: 'online',
				host_fingerprint: fingerprint(), pubkey: k.publicKeyB64, pubkey_fingerprint: await pubkeyFingerprint(k.publicKeyB64),
				agent_version: '0.1.0', last_seen: Date.now(), created_at: new Date().toISOString(),
				resources: { cpu_pct: cpuPct, mem_used_mb: 800, mem_total_mb: 4096, disk_used_gb: 6, disk_total_gb: 80 }
			});
			for (const s of S.secrets) if (s.user_id === uid && s.kind === 'model') s.nodes.push(id);
			save();
			return id;
		},
		/** make a server not ready for runs (the hub then answers 409 no_server_ready): agent down, still installing, no model key */
		setNodeReadiness(nodeId: string, patch: { agent_ok?: boolean; install_phase?: string; no_model_key?: boolean }) {
			const n = S.nodes.find((x) => x.id === nodeId);
			if (!n) throw new Error('no such node');
			if (patch.agent_ok !== undefined) n.agent_ok = patch.agent_ok;
			if (patch.install_phase !== undefined) n.install_phase = patch.install_phase;
			if (patch.no_model_key !== undefined) patch.no_model_key ? noKeyNodes.add(nodeId) : noKeyNodes.delete(nodeId);
			save();
			emit(n.user_id, 'node_status', { node: nodeOut(n) });
		},
		/** the bodies the panel POSTed to /api/tasks/{id}/respond */
		responds: () => respondLog.slice(),
		sends: () => sendLog.slice(),
		setNodeStatus(nodeId: string, status: SynusNode['status']) {
			const n = S.nodes.find((x) => x.id === nodeId);
			if (!n) throw new Error('no such node');
			n.status = status;
			save();
			emit(n.user_id, 'node_status', { node: nodeOut(n) });
		},
		/** simulate a hub whose installer has not been stamped (SSH + one-command connect fail) */
		setInstallerStamped(v: boolean) {
			installerStamped = v;
		},
		/** turn Google / GitHub sign-in on or off (the hub needs OAuth client credentials for it) */
		setConnectorEnabled(type: string, on: boolean) {
			connectorsEnabled[type] = on;
			try {
				localStorage.setItem(ENABLED_KEY, JSON.stringify(connectorsEnabled));
			} catch {
				/* ignore */
			}
		},
		connectors: () => S.connectors.map((c) => ({ id: c.id, type: c.type, label: c.label, catalog_id: c.catalog_id })),
		files: () => S.files.map((f) => ({ id: f.id, name: f.name, size: f.size, thread_id: f.thread_id })),
		projects: () => S.projects.map((p) => ({ id: p.id, name: p.name, node_id: p.node_id, status: p.status })),
		/** what the mock "database" holds for passwords/sessions (must be hashes) */
		dbDump: () => JSON.stringify({ users: S.users, sessions: S.sessions })
	};
}
