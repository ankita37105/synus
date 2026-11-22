// Pure helpers for the Fleet page: filters, grouping into list rows, and the calm capacity line.
import type { FleetServer, FleetTask, NodeCapacity, TaskStatus } from '$lib/api/types';

export type FleetFilter = 'all' | 'needs' | 'working' | 'queued' | 'done';
export type FleetGroup = 'server' | 'project';

export const FILTER_LABEL: Record<FleetFilter, string> = {
	all: 'All',
	needs: 'Needs you',
	working: 'Working',
	queued: 'Queued',
	done: 'Done'
};

export function bucket(t: FleetTask): Exclude<FleetFilter, 'all'> {
	if (t.needs_you || t.status === 'waiting') return 'needs';
	if (t.status === 'running') return 'working';
	if (t.status === 'queued') return 'queued';
	return 'done';
}

export const matches = (t: FleetTask, f: FleetFilter) => f === 'all' || bucket(t) === f;

export const STATUS_WORD: Record<TaskStatus, string> = {
	queued: 'Queued',
	running: 'Working',
	waiting: 'Needs you',
	done: 'Done',
	failed: 'Failed',
	stopped: 'Stopped'
};

const RANK: Record<ReturnType<typeof bucket>, number> = { needs: 0, working: 1, queued: 2, done: 3 };

/** needs you first, then working, queued, finished; newest first inside each */
export function byUrgency(a: FleetTask, b: FleetTask): number {
	return RANK[bucket(a)] - RANK[bucket(b)] || (b.updated_at ?? 0) - (a.updated_at ?? 0) || a.id.localeCompare(b.id);
}

/** "12/24 runs · 40 helpers · 3 queued" (zero parts dropped, except the runs) */
export function capacityLine(c: NodeCapacity): string {
	const parts = [`${c.running}/${c.max_runs} runs`];
	if (c.helpers_running > 0) parts.push(`${c.helpers_running} ${c.helpers_running === 1 ? 'helper' : 'helpers'}`);
	if (c.queued > 0) parts.push(`${c.queued} queued`);
	return parts.join(' · ');
}

/** fill of the capacity bar, 0..1 */
export const load = (c: NodeCapacity | null | undefined) => (c && c.max_runs > 0 ? Math.min(1, c.running / c.max_runs) : 0);

export type FleetRow =
	| { kind: 'head'; id: string; label: string; detail: string }
	| { kind: 'task'; id: string; task: FleetTask; sub: string };

/**
 * Flatten tasks into list rows: a header per group, then its tasks by urgency. Groups that need you
 * come first; empty groups are left out.
 */
export function buildRows(
	tasks: FleetTask[],
	servers: FleetServer[],
	group: FleetGroup,
	filter: FleetFilter,
	onlyServer: string | null = null
): FleetRow[] {
	const serverName = new Map(servers.map((s) => [s.id, s.name]));
	const shown = tasks.filter((t) => matches(t, filter) && (!onlyServer || t.node_id === onlyServer));
	const groups = new Map<string, { label: string; tasks: FleetTask[] }>();
	for (const t of shown) {
		const gid = group === 'server' ? t.node_id || '' : t.project_id || '';
		const label =
			group === 'server'
				? (t.node_id ? serverName.get(t.node_id) ?? 'Unknown server' : 'Waiting for a server')
				: (t.project_id ? t.project_name ?? 'Project' : 'Quick chats');
		const g = groups.get(gid) ?? { label, tasks: [] };
		g.tasks.push(t);
		groups.set(gid, g);
	}
	const list = [...groups.entries()].map(([gid, g]) => ({ gid, ...g, tasks: g.tasks.sort(byUrgency) }));
	const needs = (g: { tasks: FleetTask[] }) => g.tasks.filter((t) => bucket(t) === 'needs').length;
	list.sort((a, b) => needs(b) - needs(a) || a.label.localeCompare(b.label));

	const rows: FleetRow[] = [];
	for (const g of list) {
		const n = needs(g);
		const detail = [`${g.tasks.length} ${g.tasks.length === 1 ? 'task' : 'tasks'}`, ...(n ? [`${n} need you`] : [])].join(' · ');
		rows.push({ kind: 'head', id: `h:${group}:${g.gid}`, label: g.label, detail });
		for (const t of g.tasks) {
			const other =
				group === 'server'
					? (t.project_id ? t.project_name ?? 'Project' : 'Quick chat')
					: (t.node_id ? serverName.get(t.node_id) ?? '' : 'Waiting for a server');
			rows.push({ kind: 'task', id: t.id, task: t, sub: other });
		}
	}
	return rows;
}

export function helpersText(t: FleetTask): string {
	if (t.agents_running > 0) return `${t.agents_running} ${t.agents_running === 1 ? 'helper' : 'helpers'}`;
	if (t.agents_total > 0 && bucket(t) === 'done') return `${t.agents_total} ${t.agents_total === 1 ? 'helper' : 'helpers'} used`;
	return '';
}
