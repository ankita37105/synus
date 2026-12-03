// App-wide state: session, onboarding flags, agent profile and the cached
// nodes / secrets / threads, plus the lifecycle of the live sync connection.
import {
	api,
	setUnauthorizedHandler,
	type SignOutReason,
	type Agent,
	type HubModel,
	type ModelMeta,
	type Onboarding,
	type Project,
	type Secret,
	type SynusNode,
	type Thread,
	type User
} from '$lib/api';
import { SyncClient } from '$lib/sync/syncClient';
import { SynusDB, dbNameFor } from '$lib/sync/db';
import { ms } from '$lib/util/time';
import { live } from './live.svelte';
import { toast } from './toast.svelte';
import { pins } from './pins.svelte';
import { announcements } from './announcements.svelte';
import { bots } from './bots.svelte';
import { sealableNodes } from '$lib/crypto/seal';

const DEFAULT_AGENT: Agent = { name: '', avatar: { shape: 'orb', color: '#2f7bff' } };

function debounce<A extends unknown[]>(fn: (...a: A) => void, wait: number) {
	let t: ReturnType<typeof setTimeout> | null = null;
	return (...a: A) => {
		if (t) clearTimeout(t);
		t = setTimeout(() => fn(...a), wait);
	};
}

class App {
	status = $state<'loading' | 'anon' | 'authed'>('loading');
	user = $state<User | null>(null);
	onboarding = $state<Onboarding | null>(null);
	agent = $state<Agent>(DEFAULT_AGENT);
	nodes = $state<SynusNode[]>([]);
	secrets = $state<Secret[]>([]);
	/** selectable models from GET /api/models (hub-stored keys and server keys) */
	models = $state<HubModel[]>([]);
	threads = $state<Thread[]>([]);
	projects = $state<Project[]>([]);
	dataLoaded = $state(false);

	private db: SynusDB | null = null;
	private client: SyncClient | null = null;

	get onboardingDone(): boolean {
		const o = this.onboarding;
		return !!o && o.has_model && o.has_node && o.has_agent_name;
	}
	get activeProjects(): Project[] {
		return this.projects.filter((p) => p.status === 'active');
	}
	/** Setup checklist state, derived from live data. */
	get setup() {
		return {
			server: this.nodes.some((n) => n.status === 'online'),
			key: this.secrets.some((s) => s.kind === 'model'),
			agent: !!this.agent.name
		};
	}
	/** the user has a model key stored on Synus, so chats can run in the cloud without a server */
	get hasCloudKey(): boolean {
		return this.secrets.some((s) => s.kind === 'model' && (s.meta as ModelMeta).storage === 'hub');
	}
	get onlineNodes(): SynusNode[] {
		return this.nodes.filter((n) => n.status === 'online');
	}
	/** Online nodes whose key the user has verified and that still report that key. */
	get sealableNodes(): SynusNode[] {
		return sealableNodes(this.nodes, pins.map);
	}
	/** Online nodes with a key the user has not verified yet. */
	get unverifiedNodes(): SynusNode[] {
		return this.nodes.filter((n) => n.status === 'online' && pins.stateOf(n) === 'unverified');
	}
	/** Nodes whose key changed since the user pinned it. */
	get mismatchedNodes(): SynusNode[] {
		return this.nodes.filter((n) => pins.stateOf(n) === 'mismatch');
	}
	get isAdmin(): boolean {
		return !!this.user?.is_admin;
	}
	/** the name of the bot on screen (the default bot when none is open) */
	get agentName(): string {
		return bots.current?.name || this.agent.name || 'Synus';
	}
	get waitingCount(): number {
		return Object.values(live.tasks).filter((t) => t.status === 'waiting').length;
	}

	constructor() {
		bots.bindThreads(() => this.threads);
		setUnauthorizedHandler((reason: SignOutReason) => {
			if (this.status === 'authed') {
				void this.signOut(false);
				toast.warn(
					reason === 'suspended'
						? 'This account has been suspended.'
						: 'Your session expired. Please log in again.'
				);
			}
		});
		live.hooks = {
			node: (n) => {
				if (typeof n === 'object' && n?.id) this.upsertNode(n);
				else this.refreshNodesSoon();
				// a finished install changes pubkeys / statuses; reconcile with the hub
				this.refreshNodesSoon();
			},
			secretAck: () => this.refreshSecretsSoon(),
			unknownThread: () => this.refreshThreadsSoon(),
			message: (m) => {
				const i = this.threads.findIndex((t) => t.id === m.thread_id);
				const t = i >= 0 ? this.threads[i] : undefined;
				const line = (m.content ?? '').split(/\s+/).join(' ').trim();
				if (!t || !line || t.last_preview === line.slice(0, 140)) return;
				const updated = [...this.threads];
				updated[i] = { ...t, last_preview: line.length > 140 ? line.slice(0, 139) + '…' : line };
				this.threads = updated;
			},
			bot: (kind, payload) => {
				if (kind === 'thread_rollover') return this.refreshThreadsSoon();
				bots.apply(kind, payload);
				// a DM linked to a bot we haven't listed yet
				if (kind === 'bot_update') this.refreshThreadsSoon();
			},
			threadTouched: (id, at) => {
				const i = this.threads.findIndex((t) => t.id === id);
				if (i < 0) return this.refreshThreadsSoon();
				const t = this.threads[i];
				if (!t) return;
				const updated = [...this.threads];
				updated[i] = { ...t, updated_at: at };
				this.threads = updated.sort((a, b) => ms(b.updated_at) - ms(a.updated_at));
			}
		};
	}

	/** Called once on app start: the HttpOnly cookie decides whether we have a session. */
	async bootstrap() {
		try {
			const me = await api.me();
			await this.enter(me.user, me.onboarding);
		} catch {
			this.status = 'anon';
		}
	}

	/** After login/register (the hub has set the session cookie). */
	async signIn(user: User) {
		const me = await api.me().catch(() => null);
		await this.enter(me?.user ?? user, me?.onboarding ?? null);
	}

	private async enter(user: User, onboarding: Onboarding | null) {
		this.user = user;
		this.onboarding = onboarding;
		this.status = 'authed';
		await this.startSync();
		void this.loadAll();
	}

	async signOut(callApi = true) {
		if (callApi) await api.logout().catch(() => {});
		this.stopSync();
		this.user = null;
		this.onboarding = null;
		this.agent = DEFAULT_AGENT;
		bots.reset();
		this.nodes = [];
		this.secrets = [];
		this.models = [];
		this.threads = [];
		this.projects = [];
		this.dataLoaded = false;
		live.reset();
		announcements.reset();
		this.status = 'anon';
	}

	// ---- data ----
	async refreshMe() {
		const me = await api.me();
		this.user = me.user;
		this.onboarding = me.onboarding;
	}
	async refreshNodes() {
		this.nodes = await api.nodes();
	}
	async refreshSecrets() {
		this.secrets = await api.secrets();
	}
	async refreshModels() {
		this.models = await api.models();
	}
	async refreshThreads() {
		this.threads = (await api.threads()).sort((a, b) => ms(b.updated_at) - ms(a.updated_at));
	}
	async refreshProjects() {
		this.projects = await api.projects();
	}
	async refreshAgent() {
		this.agent = await api.getAgent();
		bots.fallback(this.agent.name, this.agent.avatar);
	}
	async refreshBots() {
		await bots.load();
		bots.fallback(this.agent.name, this.agent.avatar);
	}
	refreshNodesSoon = debounce(() => void this.refreshNodes().catch(() => {}), 250);
	refreshSecretsSoon = debounce(() => {
		void this.refreshSecrets().catch(() => {});
		void this.refreshModels().catch(() => {});
	}, 250);
	refreshThreadsSoon = debounce(() => void this.refreshThreads().catch(() => {}), 400);

	upsertNode(n: SynusNode) {
		const i = this.nodes.findIndex((x) => x.id === n.id);
		this.nodes = i >= 0 ? this.nodes.map((x, j) => (j === i ? { ...x, ...n } : x)) : [...this.nodes, n];
	}

	async loadAll() {
		const results = await Promise.allSettled([
			this.refreshNodes(),
			this.refreshSecrets(),
			// an older hub without /api/models just yields an empty list (the composer falls back to secrets)
			this.refreshModels().catch(() => {}),
			this.refreshThreads(),
			this.refreshProjects(),
			this.refreshAgent(),
			this.refreshBots(),
			api.tasks().then((t) => live.setTasks(t))
		]);
		this.dataLoaded = true;
		const failed = results.find((r) => r.status === 'rejected');
		if (failed && failed.status === 'rejected') toast.err(failed.reason);
	}

	/** Refresh onboarding flags and nodes/secrets/agent after a change. */
	async refreshAfterChange() {
		await Promise.allSettled([
			this.refreshMe(),
			this.refreshNodes(),
			this.refreshSecrets(),
			this.refreshModels(),
			this.refreshAgent(),
			this.refreshBots()
		]);
	}

	// ---- sync lifecycle ----
	private async startSync() {
		this.stopSync();
		if (!this.user) return;
		live.reset();
		const db = new SynusDB(dbNameFor(this.user.id));
		this.db = db;
		try {
			const stored = await db.loadAll();
			live.applyEvents(stored);
			void db.prune();
		} catch {
			/* IndexedDB unavailable: continue without local replay */
		}
		this.client = new SyncClient({
			db,
			onDisconnect: () => void api.me().catch(() => {}), // a 401 here signs us out
			onEvents: (evs) => live.applyEvents(evs),
			onStatus: (s) => (live.status = s),
			onCaughtUp: () => (live.caughtUp = true),
			// the hub's log was reset or restored: drop what we derived from the old one and resync
			onReset: () => {
				const st = live.status;
				live.reset();
				live.status = st;
				void api.tasks().then((t) => live.setTasks(t)).catch(() => {});
				this.refreshThreadsSoon();
			}
		});
		void this.client.open();
	}

	private stopSync() {
		this.client?.close();
		this.client = null;
		this.db?.close();
		this.db = null;
	}
}

export const app = new App();
