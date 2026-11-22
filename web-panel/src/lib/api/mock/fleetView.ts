// Mock (VITE_MOCK=1) for GET /api/fleet: 6 servers and ~140 tasks across 9 projects that drift a
// little on every request (runs finish, queued ones start, some start waiting for you), so the Fleet
// page has something alive to show. Your own chats are used as the first tasks' thread ids so a click
// opens a real chat. Test hooks: window.__synusMockFleetView.
import type { FleetServer, FleetTask, FleetView, NodeStatus, TaskStatus } from '../types';

type Handler = (a: { uid: string }) => Promise<Response> | Response;
export interface FleetViewMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	/** the user's chats (newest first is fine); used for the first tasks' thread ids */
	threads?: (uid: string) => { id: string; title: string; project_id?: string | null }[];
}

const SERVERS: { id: string; name: string; status: NodeStatus; max_runs: number; max_helpers: number }[] = [
	{ id: 'fleet-n1', name: 'atlas', status: 'online', max_runs: 24, max_helpers: 64 },
	{ id: 'fleet-n2', name: 'birch', status: 'online', max_runs: 16, max_helpers: 48 },
	{ id: 'fleet-n3', name: 'cedar', status: 'online', max_runs: 12, max_helpers: 32 },
	{ id: 'fleet-n4', name: 'dune', status: 'online', max_runs: 8, max_helpers: 24 },
	{ id: 'fleet-n5', name: 'ember', status: 'online', max_runs: 8, max_helpers: 16 },
	{ id: 'fleet-n6', name: 'fjord', status: 'offline', max_runs: 4, max_helpers: 8 }
];
const PROJECTS = [
	'Shop relaunch', 'Docs site', 'Data pipeline', 'Mobile app', 'Growth', 'Support inbox', 'Billing', 'Research', 'Infra'
].map((name, i) => ({ id: `fleet-p${i + 1}`, name }));
const VERBS = ['Fix', 'Write', 'Check', 'Draft', 'Audit', 'Update', 'Clean up', 'Compare', 'Plan', 'Test', 'Summarise', 'Migrate'];
const THINGS = [
	'checkout flow', 'pricing page copy', 'nightly import', 'login on Android', 'SEO for the blog', 'refund replies',
	'invoice PDFs', 'competitor notes', 'TLS certificates', 'search results', 'onboarding emails', 'API rate limits',
	'image sizes', 'release notes', 'broken links', 'cart analytics', 'backup restore', 'push notifications'
];

// small deterministic PRNG so the first load always looks the same
function rng(seed: number) {
	let s = seed >>> 0;
	return () => ((s = (s * 1664525 + 1013904223) >>> 0) / 2 ** 32);
}

export function registerFleetViewMock({ route, json, threads }: FleetViewMockCtx): void {
	const r = rng(42);
	const pick = <T>(a: T[]): T => a[Math.floor(r() * a.length)] as T;
	const online = SERVERS.filter((s) => s.status === 'online');
	let tasks: FleetTask[] = [];
	const now = Date.now();

	for (let i = 0; i < 140; i++) {
		const p = pick(PROJECTS);
		const x = r();
		const status: TaskStatus = x < 0.5 ? 'running' : x < 0.62 ? 'waiting' : x < 0.72 ? 'queued' : x < 0.95 ? 'done' : 'failed';
		const total = status === 'queued' ? 0 : Math.floor(r() * 7);
		tasks.push({
			id: `fleet-k${i + 1}`,
			thread_id: `fleet-t${i + 1}`,
			project_id: r() < 0.08 ? (i % 2 ? null : '') : p.id,
			node_id: status === 'queued' && r() < 0.5 ? '' : pick(online).id,
			title: `${pick(VERBS)} ${pick(THINGS)}`,
			status,
			agents_total: total,
			agents_running: status === 'running' || status === 'waiting' ? Math.ceil(total * r()) : 0,
			needs_you: status === 'waiting',
			updated_at: now - Math.floor(r() * 3600_000)
		});
	}
	// keep every server under its run limit: overflow becomes queued on that server
	for (const s of online) {
		const mine = tasks.filter((t) => t.node_id === s.id && (t.status === 'running' || t.status === 'waiting'));
		for (const t of mine.slice(s.max_runs)) Object.assign(t, { status: 'queued', agents_running: 0, needs_you: false });
	}

	const projectName = (id: string | null) => (id ? PROJECTS.find((p) => p.id === id)?.name : undefined);
	const open = (t: FleetTask) => t.status === 'running' || t.status === 'waiting';

	/** one step of life: a few runs finish, queued ones take free slots, some ask for you */
	function drift() {
		const d = Math.random;
		for (const t of tasks) {
			if (t.status === 'running') {
				const roll = d();
				if (roll < 0.03) Object.assign(t, { status: 'done', agents_running: 0, updated_at: Date.now() });
				else if (roll < 0.045) Object.assign(t, { status: 'waiting', needs_you: true, updated_at: Date.now() });
				else if (roll < 0.15 && t.agents_total > 0)
					t.agents_running = Math.max(0, Math.min(t.agents_total, t.agents_running + (d() < 0.5 ? -1 : 1)));
				else if (roll < 0.18) {
					t.agents_total += 1;
					t.agents_running += 1;
				}
			} else if (t.status === 'waiting' && d() < 0.04) {
				Object.assign(t, { status: 'running', needs_you: false, updated_at: Date.now() });
			}
		}
		for (const s of online) {
			let used = tasks.filter((t) => t.node_id === s.id && open(t)).length;
			for (const t of tasks) {
				if (used >= s.max_runs) break;
				if (t.status !== 'queued' || (t.node_id && t.node_id !== s.id) || d() > 0.3) continue;
				Object.assign(t, { status: 'running', node_id: s.id, agents_total: 1, agents_running: 1, updated_at: Date.now() });
				used++;
			}
		}
	}

	function view(uid: string): FleetView {
		const mine = threads?.(uid) ?? [];
		const servers: FleetServer[] = SERVERS.map((s) => {
			const on = tasks.filter((t) => t.node_id === s.id);
			return {
				id: s.id,
				name: s.name,
				status: s.status,
				// offline servers (and older links) report no capacity
				capacity: s.status !== 'online' ? null : {
					max_runs: s.max_runs,
					running: on.filter(open).length,
					queued: on.filter((t) => t.status === 'queued').length,
					max_helpers: s.max_helpers,
					helpers_running: Math.min(s.max_helpers, on.reduce((n, t) => n + t.agents_running, 0))
				}
			};
		});
		return {
			servers,
			tasks: tasks.map((t, i) => {
				const real = mine[i];
				return { ...t, ...(real ? { thread_id: real.id } : {}), project_name: projectName(t.project_id) };
			})
		};
	}

	route('GET', '/api/fleet', ({ uid }) => {
		drift();
		return json(200, view(uid));
	});

	if (typeof window !== 'undefined') {
		(window as unknown as { __synusMockFleetView: unknown }).__synusMockFleetView = {
			/** replace every task (servers stay) */
			setTasks(next: FleetTask[]) {
				tasks = next.map((t) => ({ ...t }));
			},
			tasks: () => tasks.map((t) => ({ ...t })),
			drift
		};
	}
}
