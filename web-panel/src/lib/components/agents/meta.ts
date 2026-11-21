// Shared display helpers for the agent panel components (docs/agent-panel-contract.md section 8).
// Pure functions only: no state, no api calls.
import type { AgentAction, AgentStatus, SubAgent, Task } from '$lib/api/types';

export type DotState = 'running' | 'waiting' | 'done' | 'error' | 'idle';
export type BadgeTone = 'neutral' | 'accent' | 'ok' | 'warn' | 'err';

export interface StatusMeta {
	label: string;
	dot: DotState;
	pulse: boolean;
	tone: BadgeTone;
}

export const STATUS: Record<AgentStatus, StatusMeta> = {
	queued: { label: 'Queued', dot: 'idle', pulse: false, tone: 'neutral' },
	running: { label: 'Running', dot: 'running', pulse: true, tone: 'accent' },
	waiting: { label: 'Needs you', dot: 'waiting', pulse: true, tone: 'warn' },
	paused: { label: 'Paused', dot: 'waiting', pulse: false, tone: 'neutral' },
	done: { label: 'Done', dot: 'done', pulse: false, tone: 'ok' },
	failed: { label: 'Failed', dot: 'error', pulse: false, tone: 'err' },
	stopped: { label: 'Stopped', dot: 'idle', pulse: false, tone: 'neutral' }
};

/** display order of the status groups in the panel */
export const STATUS_ORDER: AgentStatus[] = ['waiting', 'running', 'paused', 'queued', 'failed', 'stopped', 'done'];

export const isFinal = (s: AgentStatus) => s === 'done' || s === 'failed' || s === 'stopped';
export const isTaskOpen = (t: Task | undefined) => !t || t.status === 'queued' || t.status === 'running' || t.status === 'waiting';

export function fmtTokens(n: number | undefined): string {
	const v = Math.max(0, n || 0);
	if (v < 1000) return String(v);
	if (v < 100_000) return `${(v / 1000).toFixed(1).replace(/\.0$/, '')}k`;
	if (v < 1_000_000) return `${Math.round(v / 1000)}k`;
	return `${(v / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
}

export function fmtCost(usd: number | undefined): string {
	if (usd == null || !Number.isFinite(usd)) return '';
	if (usd === 0) return '$0';
	if (usd < 0.01) return '<$0.01';
	return `$${usd.toFixed(usd < 10 ? 2 : 1)}`;
}

/** wall time of an agent so far (or in total once it ended), in ms */
export function elapsedMs(a: Pick<SubAgent, 'started_at' | 'ended_at'>, now: number): number {
	if (!a.started_at) return 0;
	return Math.max(0, (a.ended_at ?? now) - a.started_at);
}

const ACTION_LABEL: Record<AgentAction, string> = {
	message: 'Message',
	pause: 'Pause',
	resume: 'Resume',
	stop: 'Stop',
	retry: 'Retry'
};

export interface ControlContext {
	/** false when GET said this runtime cannot run or control subagents */
	supported: boolean;
	taskOpen: boolean;
}

/**
 * Why a control is unavailable right now, or null when `agent.can` allows it. The text goes into
 * the button's title and aria-describedby, so it must say what is true, not guess.
 */
export function disabledReason(a: SubAgent, action: AgentAction, ctx: ControlContext): string | null {
	if (a.can.includes(action)) return null;
	// a finished helper (or one whose task ended) still takes messages: they start a follow-up run
	if (action === 'message' && messageMode(a, ctx) === 'followup') return null;
	const what = ACTION_LABEL[action];
	if (a.kind === 'task') {
		if (action === 'stop') return isFinal(a.status) ? 'This delegated task has already finished.' : 'Stop is not available for this task right now.';
		return `${what} is not available: a delegated task can only be stopped from here.`;
	}
	if (!ctx.taskOpen) return 'The task has finished, so its agents cannot be controlled. Send a new message to continue.';
	if (!ctx.supported) return 'This task runs where agents cannot be controlled (Synus cloud or an older server).';
	if (!a.can.length && !isFinal(a.status)) return 'This server reports agents but not controls. Update Synus on the server to control them.';
	switch (action) {
		case 'retry':
			return isFinal(a.status) ? 'Retry is not available for this agent.' : 'Only an agent that has finished can be retried.';
		case 'resume':
			return a.status === 'paused' ? 'Resume is not available right now.' : 'This agent is not paused.';
		case 'pause':
			if (a.status === 'paused') return 'This agent is already paused.';
			return isFinal(a.status) ? 'This agent has finished.' : 'Pause is not available right now.';
		case 'stop':
			return isFinal(a.status) ? 'This agent has finished.' : 'Stop is not available right now.';
		case 'message':
			return 'This agent is not taking messages right now.';
	}
}

/**
 * How a message to this agent is delivered: 'steer' = into the live run (agents.message),
 * 'followup' = a new run in the same chat that continues its work (agents.followup),
 * null = delegated tasks, which take no messages.
 */
export function messageMode(a: SubAgent, ctx: ControlContext): 'steer' | 'followup' | null {
	if (a.kind === 'task') return null;
	if (isFinal(a.status) || !ctx.taskOpen) return 'followup';
	return 'steer';
}

/** "45s", "38 min", "2 h 5 min" */
export function fmtSpan(ms: number): string {
	const s = Math.max(0, Math.round(ms / 1000));
	if (s < 60) return `${s}s`;
	const m = Math.round(s / 60);
	if (m < 60) return `${m} min`;
	const h = Math.floor(m / 60);
	return m % 60 ? `${h} h ${m % 60} min` : `${h} h`;
}

/** one quiet line under the header: "38 min · 22 steps · 932k tokens" (parts that are unknown are left out) */
export function quietStats(a: SubAgent, now: number): string {
	const parts: string[] = [];
	if (a.started_at) parts.push(fmtSpan(elapsedMs(a, now)));
	if (a.steps.length) parts.push(`${a.steps.length} step${a.steps.length === 1 ? '' : 's'}`);
	const tok = (a.tokens_in || 0) + (a.tokens_out || 0);
	if (a.kind !== 'task' && tok > 0) parts.push(`${fmtTokens(tok)} tokens`);
	return parts.join(' · ');
}

/** last segment of a path: "seo/out/audit.md" -> "audit.md" */
export function baseName(path: string): string {
	const p = (path ?? '').replace(/[\\/]+$/, '');
	const i = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'));
	return i >= 0 ? p.slice(i + 1) : p;
}

const HUES = [212, 262, 162, 32, 332, 190, 12, 282, 92, 232];

/** a stable, calm colour per agent (hash of the id) for its monogram */
export function agentHue(id: string): number {
	let h = 0;
	for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) | 0;
	return HUES[Math.abs(h) % HUES.length]!;
}

/** "Agent 3" -> "3", "Keyword research" -> "KR" */
export function monogram(name: string): string {
	const m = /^agent\s+(\d+)$/i.exec(name.trim());
	if (m) return m[1]!.slice(0, 3);
	const words = name.trim().split(/[\s&:/_-]+/).filter((w) => /[A-Za-z0-9]/.test(w));
	if (!words.length) return '?';
	return (words.length === 1 ? words[0]!.slice(0, 2) : words[0]![0]! + words[1]![0]!).toUpperCase();
}

/** case-insensitive match on name, goal, role, current step and model; every word must match */
export function matches(a: SubAgent, query: string): boolean {
	const words = query.toLowerCase().split(/\s+/).filter(Boolean);
	if (!words.length) return true;
	const hay = `${a.name} ${a.goal} ${a.role} ${a.current_step} ${a.model} ${STATUS[a.status].label}`.toLowerCase();
	return words.every((w) => hay.includes(w));
}

/** first line of a summary, clipped for table cells */
export function oneLine(s: string, max = 140): string {
	const line = (s ?? '').trim().split('\n').find((l) => l.trim()) ?? '';
	const t = line.replace(/^[#>*\-\s]+/, '').trim();
	return t.length > max ? `${t.slice(0, max - 1)}…` : t;
}

/** one sentence per status change, for the polite live region */
export function statusSentence(a: SubAgent): string {
	switch (a.status) {
		case 'running':
			return `${a.name} is running${a.current_step ? `: ${a.current_step}` : ''}.`;
		case 'waiting':
			return `${a.name} needs you.`;
		case 'paused':
			return `${a.name} is paused.`;
		case 'queued':
			return `${a.name} is queued.`;
		case 'done':
			return `${a.name} finished.`;
		case 'failed':
			return `${a.name} failed${a.error ? `: ${a.error}` : ''}.`;
		case 'stopped':
			return `${a.name} was stopped.`;
	}
}

/**
 * Modal moves its root to <body> (portal). If the component that owns an open modal is destroyed
 * (an agent card remounts when its status group changes, a task block re-renders), Svelte cannot
 * remove that moved node and an inert, unclickable dialog stays on screen. Owners put
 * `<span data-modal-owner={uid} hidden></span>` inside the modal and call this on destroy.
 */
export function sweepModal(uid: string): void {
	if (typeof document === 'undefined') return;
	const marker = document.querySelector(`[data-modal-owner="${uid}"]`);
	const root = marker?.closest('body > *');
	if (root && root.parentElement === document.body) root.remove();
}

/** one short, plain sentence for the sidebar roster: what this agent is doing right now */
export function plainStatus(a: SubAgent): string {
	switch (a.status) {
		case 'running':
			return a.current_step || 'Working on it…';
		case 'waiting':
			return 'Needs your answer';
		case 'paused':
			return 'Paused';
		case 'queued':
			return 'Waiting to start';
		case 'done':
			return oneLine(a.summary, 80) || 'Finished';
		case 'failed':
			return a.error ? `Hit a problem: ${oneLine(a.error, 60)}` : 'Hit a problem';
		case 'stopped':
			return 'Stopped';
	}
}
