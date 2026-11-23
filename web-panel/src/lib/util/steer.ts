import { ms } from './time';

interface SteerMsg {
	task_id?: string | null | undefined;
	created_at: string | number;
	read_at?: string | number | null | undefined;
}
interface SteerTask {
	started_at: string | number;
	status: string;
}

const OPEN = new Set(['running', 'waiting', 'queued']);

/** HH:MM in the viewer's local time */
export function clock(v: string | number): string {
	const d = new Date(ms(v));
	return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

/**
 * The line under a user message that was written while the agent worked (steer), from real data:
 * `read_at` when the hub reported it, otherwise by whether the task still runs. Without a read_at,
 * a message counts as a mid-run one when it was created >3s after its task started (the first message
 * of a run is not a steer). Null = no note.
 */
export function steerNote(m: SteerMsg, task: SteerTask | undefined, agent: string): string | null {
	if (m.read_at) return `Read by ${agent} · ${clock(m.read_at)}`;
	if (!m.task_id || !task) return null;
	if (ms(m.created_at) - ms(task.started_at) < 3000) return null;
	return OPEN.has(task.status)
		? `Waiting for ${agent} to read it`
		: `Sent while ${agent} was working — not read before the run ended`;
}
