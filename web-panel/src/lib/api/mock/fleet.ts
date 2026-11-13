// Mock (VITE_MOCK=1) for the fleet endpoints: GET /api/fleet/plans?thread_id=, GET /api/fleet/claims,
// POST /api/fleet/plans/{id}/stop and /lanes/{label}/stop. Plans live in memory (a reload clears them).
// Test hooks: window.__synusMockFleet.
import type { FleetClaim, FleetLane, FleetPlan } from '../types';

type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
export interface FleetMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
}

const FINAL = ['done', 'failed', 'stopped'];

export function registerFleetMock({ route, json, fail }: FleetMockCtx): void {
	const plans: FleetPlan[] = [];
	let claims: FleetClaim[] = [];

	route('GET', '/api/fleet/plans', ({ q }) => {
		const thread = q.get('thread_id');
		return json(200, { plans: thread ? plans.filter((p) => p.thread_id === thread) : [] });
	});
	route('GET', '/api/fleet/claims', () => json(200, { claims }));
	route('POST', '/api/fleet/plans/([^/]+)/stop', ({ m }) => {
		const p = plans.find((x) => x.id === decodeURIComponent(m[1] as string));
		if (!p) return fail(404, 'plan_not_found', 'No such plan.');
		for (const l of p.lanes) if (!FINAL.includes(l.status)) l.status = 'stopped';
		p.status = 'stopped';
		return json(200, { ok: true });
	});
	route('POST', '/api/fleet/plans/([^/]+)/lanes/([^/]+)/stop', ({ m }) => {
		const p = plans.find((x) => x.id === decodeURIComponent(m[1] as string));
		const l = p?.lanes.find((x) => x.label === decodeURIComponent(m[2] as string));
		if (!p || !l) return fail(404, 'lane_not_found', 'No such lane.');
		if (!FINAL.includes(l.status)) l.status = 'stopped';
		return json(200, { ok: true });
	});

	if (typeof window !== 'undefined') {
		(window as unknown as { __synusMockFleet: unknown }).__synusMockFleet = {
			/** add a plan to a chat; lanes default to one running attempt each */
			seedPlan(thread_id: string, lanes: Partial<FleetLane>[], id = `plan-${plans.length + 1}`) {
				plans.push({
					id,
					thread_id,
					status: 'running',
					created_at: Math.floor(Date.now() / 1000),
					lanes: lanes.map((l, i) => ({
						plan_id: id,
						label: `lane-${i + 1}`,
						target: l.label ?? `lane-${i + 1}`,
						task_id: `task-${id}-${i + 1}`,
						attempt: 1,
						node_id: '',
						status: 'running',
						steps_done: 0,
						...l
					}))
				});
				return id;
			},
			/** change one lane (e.g. finish it, or move it to another server as attempt 2) */
			setLane(planId: string, label: string, fields: Partial<FleetLane>) {
				const l = plans.find((p) => p.id === planId)?.lanes.find((x) => x.label === label);
				if (l) Object.assign(l, fields);
				const p = plans.find((x) => x.id === planId);
				if (p && p.lanes.every((x) => FINAL.includes(x.status))) p.status = 'done';
			},
			setClaims(next: FleetClaim[]) {
				claims = next;
			},
			reset() {
				plans.length = 0;
				claims = [];
			},
			plans: () => plans.map((p) => ({ ...p, lanes: p.lanes.map((l) => ({ ...l })) }))
		};
	}
}
