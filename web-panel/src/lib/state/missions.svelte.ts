// Missions (an agent that keeps working on a chat's goal in cycles) and per-chat settings (Bypass).
// Contract: docs/autonomy-contract.md sections 4.2 and 5. Folded from GET/PUT and from the
// `mission_updated` sync event (live.svelte.ts forwards it here).
import { api } from '$lib/api';
import type { Mission, MissionBody, MissionPlanStep, MissionUpdatedPayload } from '$lib/api/types';
import type { StoredEvent } from '$lib/sync/types';
import { toast } from './toast.svelte';

const MAX_GOAL = 8000;

const PLAN_STATES = ['pending', 'running', 'done', 'blocked'] as const;

/** a plan from the wire: only well-formed steps, at most 12 */
export function normPlan(raw: unknown): MissionPlanStep[] {
	if (!Array.isArray(raw)) return [];
	const out: MissionPlanStep[] = [];
	for (const s of raw) {
		if (!s || typeof s !== 'object') continue;
		const r = s as Partial<MissionPlanStep>;
		const title = typeof r.title === 'string' ? r.title.trim() : '';
		if (!title) continue;
		const state = PLAN_STATES.find((x) => x === r.state) ?? 'pending';
		out.push({ title, state, ...(typeof r.note === 'string' && r.note.trim() ? { note: r.note.trim() } : {}) });
		if (out.length === 12) break;
	}
	return out;
}

/** fill what a partial source left out (an older hub, a sloppy event) */
export function normMission(raw: unknown, threadId: string): Mission | null {
	if (!raw || typeof raw !== 'object') return null;
	const r = raw as Partial<Mission>;
	const state = r.state === 'active' || r.state === 'paused' || r.state === 'blocked' || r.state === 'done' ? r.state : 'paused';
	const num = (v: unknown, d = 0) => (typeof v === 'number' && Number.isFinite(v) ? v : d);
	return {
		thread_id: r.thread_id || threadId,
		goal: typeof r.goal === 'string' ? r.goal : '',
		state,
		cycle: num(r.cycle),
		cycles_today: num(r.cycles_today),
		daily_cap: num(r.daily_cap, 200),
		next_wake_at: num(r.next_wake_at),
		idle: num(r.idle),
		last_report: typeof r.last_report === 'string' ? r.last_report : '',
		needs: Array.isArray(r.needs) ? r.needs.map(String) : [],
		plan: normPlan(r.plan),
		updated_at: num(r.updated_at),
		...(r.created_at ? { created_at: num(r.created_at) } : {})
	};
}

class MissionsState {
	/** thread_id -> its mission (null = none; absent = not loaded yet) */
	byThread = $state<Record<string, Mission | null>>({});
	/** thread_id -> a PUT in flight */
	busy = $state<Record<string, boolean>>({});

	get(threadId: string): Mission | null {
		return this.byThread[threadId] ?? null;
	}
	/** the mission bar is worth showing: a finished mission hides 10 minutes after it ended */
	shown(threadId: string, now = Date.now()): Mission | null {
		const m = this.byThread[threadId];
		if (!m) return null;
		if (m.state === 'done' && m.updated_at) {
			const ms = m.updated_at < 1e12 ? m.updated_at * 1000 : m.updated_at;
			if (now - ms > 10 * 60_000) return null;
		}
		return m;
	}
	/** the mission keeps working (active), or waits for the user (blocked) */
	isOn(threadId: string): boolean {
		const s = this.byThread[threadId]?.state;
		return s === 'active' || s === 'blocked';
	}

	/** keep the newer copy: an older event or reply never overwrites a newer one */
	private put(threadId: string, m: Mission | null) {
		const cur = this.byThread[threadId];
		if (m && cur && cur.updated_at && m.updated_at && m.updated_at < cur.updated_at) return;
		this.byThread = { ...this.byThread, [threadId]: m };
	}

	async load(threadId: string): Promise<Mission | null> {
		if (!threadId) return null;
		try {
			const m = normMission(await api.mission(threadId), threadId);
			this.put(threadId, m);
			return m;
		} catch {
			// an older hub without missions: treat as none
			if (!(threadId in this.byThread)) this.byThread = { ...this.byThread, [threadId]: null };
			return this.get(threadId);
		}
	}

	/** PUT /api/threads/{id}/mission; toasts on error and returns null */
	async set(threadId: string, body: MissionBody): Promise<Mission | null> {
		if (!threadId || this.busy[threadId]) return null;
		const goal = body.goal?.trim();
		if (body.state === 'active' && !goal && !this.get(threadId)?.goal) {
			toast.push('warn', 'Say what your bot should keep working on.');
			return null;
		}
		if (goal && [...goal].length > MAX_GOAL) {
			toast.push('warn', 'The goal is too long (8000 characters at most).');
			return null;
		}
		this.busy = { ...this.busy, [threadId]: true };
		try {
			const m = normMission(await api.setMission(threadId, { ...body, ...(goal ? { goal } : {}) }), threadId);
			// the reply is the newest state: take it even if an event raced ahead with the same time
			this.byThread = { ...this.byThread, [threadId]: m };
			return m;
		} catch (e) {
			toast.err(e);
			return null;
		} finally {
			const next = { ...this.busy };
			delete next[threadId];
			this.busy = next;
		}
	}

	start(threadId: string, goal: string) {
		return this.set(threadId, { goal, state: 'active' });
	}
	pause(threadId: string) {
		return this.set(threadId, { state: 'paused' });
	}
	resume(threadId: string) {
		return this.set(threadId, { state: 'active' });
	}
	finish(threadId: string) {
		return this.set(threadId, { state: 'done' });
	}

	/** a `mission_updated` sync event */
	apply(ev: StoredEvent): void {
		if (ev.kind !== 'mission_updated') return;
		const p = ev.payload as Partial<MissionUpdatedPayload> | null;
		const threadId = p?.thread_id || ev.threadId;
		if (!threadId) return;
		this.put(threadId, p?.mission ? normMission(p.mission, threadId) : null);
	}

	reset(): void {
		this.byThread = {};
		this.busy = {};
	}
}

/** per-chat settings: Bypass (auto-approve everything except deny rules and catastrophic commands) */
class ThreadSettingsState {
	/** thread_id -> Bypass on (absent = not loaded, treated as off) */
	bypass = $state<Record<string, boolean>>({});
	busy = $state<Record<string, boolean>>({});

	isBypass(threadId: string): boolean {
		return this.bypass[threadId] === true;
	}

	async load(threadId: string): Promise<boolean> {
		if (!threadId) return false;
		try {
			const s = await api.threadSettings(threadId);
			this.bypass = { ...this.bypass, [threadId]: s.bypass };
		} catch {
			/* older hub: Bypass stays off */
		}
		return this.isBypass(threadId);
	}

	/** optimistic: flips at once, rolls back (with a toast) when the hub refuses */
	async setBypass(threadId: string, on: boolean): Promise<boolean> {
		if (!threadId || this.busy[threadId]) return false;
		const prev = this.isBypass(threadId);
		this.bypass = { ...this.bypass, [threadId]: on };
		this.busy = { ...this.busy, [threadId]: true };
		try {
			const s = await api.setThreadSettings(threadId, { bypass: on });
			this.bypass = { ...this.bypass, [threadId]: s.bypass };
			return true;
		} catch (e) {
			this.bypass = { ...this.bypass, [threadId]: prev };
			toast.err(e);
			return false;
		} finally {
			const next = { ...this.busy };
			delete next[threadId];
			this.busy = next;
		}
	}

	reset(): void {
		this.bypass = {};
		this.busy = {};
	}
}

export const missions = new MissionsState();
export const threadSettings = new ThreadSettingsState();
