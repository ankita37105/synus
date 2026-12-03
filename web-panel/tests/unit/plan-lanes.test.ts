import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { tick } from 'svelte';
import PlanLanes from '$lib/components/PlanLanes.svelte';
import ApprovalCard from '$lib/components/ApprovalCard.svelte';
import { api } from '$lib/api';
import type { FleetLane, FleetPlan, SynusNode, Task } from '$lib/api/types';
import { app } from '$lib/state/app.svelte';
import { fleet } from '$lib/state/fleet.svelte';
import { live, type ApprovalRow } from '$lib/state/live.svelte';

const node = (id: string, name: string): SynusNode =>
	({ id, name, host: '', port: 22, status: 'online', host_fingerprint: '', pubkey: '', agent_version: '', resources: null, last_seen: null, created_at: 0 }) as SynusNode;

const lane = (over: Partial<FleetLane>): FleetLane => ({
	plan_id: 'p1', label: 'web-1', target: 'web-1', task_id: 't1', attempt: 1, node_id: 'n1', status: 'running', steps_done: 0, ...over
});
const plan = (lanes: FleetLane[], over: Partial<FleetPlan> = {}): FleetPlan => ({
	id: 'p1', thread_id: 'th1', status: 'running', created_at: 1, lanes, ...over
});

let comp: ReturnType<typeof mount> | undefined;
async function show(plans: FleetPlan[]) {
	vi.spyOn(api, 'fleetPlans').mockResolvedValue(plans);
	comp = mount(PlanLanes, { target: document.body, props: { threadId: 'th1', every: 20 } });
	flushSync();
	await vi.waitFor(() => expect(document.querySelector('[data-testid="plan-lanes"]')).not.toBeNull());
	await tick();
}
const lanes = () => [...document.querySelectorAll<HTMLElement>('[data-testid="lane"]')];

beforeEach(() => {
	app.nodes = [node('n1', 'vps-1'), node('n2', 'vps-2'), node('n3', 'vps-3')];
});
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	live.reset();
	fleet.reset();
	app.nodes = [];
});

describe('PlanLanes', () => {
	it('renders one lane per server with its status, and Stop only while it runs', async () => {
		await show([
			plan([
				lane({ label: 'web-1', task_id: 't1', node_id: 'n1', status: 'running' }),
				lane({ label: 'web-2', task_id: 't2', node_id: 'n2', status: 'done', summary: '3 orders' }),
				lane({ label: 'web-3', task_id: 't3', node_id: 'n3', status: 'failed', error: 'server went offline' }),
				lane({ label: 'web-4', task_id: '', node_id: '', status: 'pending', target: 'tag:web' })
			])
		]);
		const rows = lanes();
		expect(rows.map((r) => r.dataset.lane)).toEqual(['web-1', 'web-2', 'web-3', 'web-4']);
		expect(rows.map((r) => r.querySelector('[data-testid="lane-status"]')?.textContent)).toEqual(['Working', 'Done', 'Failed', 'Queued']);
		expect(rows[0]!.querySelector('[aria-label="Stop web-1"]')).not.toBeNull();
		expect(rows[1]!.querySelector('[aria-label^="Stop"]')).toBeNull(); // finished
		expect(rows[2]!.querySelector('[aria-label^="Stop"]')).toBeNull();
		expect(rows[3]!.querySelector('[aria-label="Stop web-4"]')).not.toBeNull(); // waiting lanes can be stopped too
		expect(rows[0]!.textContent).toContain('vps-1'); // the server badge
		expect(document.querySelector('[data-testid="plan-lanes"]')?.textContent).toContain('Running on 4 servers');
	});

	it('shows an attempt badge only for a lane that was moved to another server', async () => {
		await show([plan([lane({ label: 'a', attempt: 1 }), lane({ label: 'b', attempt: 2, task_id: 't9', node_id: 'n3' })])]);
		const [a, b] = lanes();
		expect(a!.querySelector('[data-testid="lane-attempt"]')).toBeNull();
		expect(b!.querySelector('[data-testid="lane-attempt"]')?.textContent?.trim()).toBe('Attempt 2');
		expect(b!.textContent).toContain('vps-3');
	});

	it('shows why a lane waits (a claim held by another lane)', async () => {
		await show([plan([lane({ label: 'second', status: 'queued', waiting: 'waiting for site:shop.example (held by first)' })])]);
		expect(lanes()[0]!.querySelector('[data-testid="lane-status"]')?.textContent).toBe('Waiting');
		expect(document.body.textContent).toContain('held by first');
	});

	it('Stop calls the lane endpoint and reloads', async () => {
		const stop = vi.spyOn(api, 'stopFleetLane').mockResolvedValue(undefined as never);
		await show([plan([lane({ label: 'web-1' })])]);
		(lanes()[0]!.querySelector('[aria-label="Stop web-1"]') as HTMLButtonElement).click();
		await vi.waitFor(() => expect(stop).toHaveBeenCalledWith('p1', 'web-1'));
	});

	it('records which lane a task belongs to for approvals', async () => {
		await show([plan([lane({ label: 'web-2', task_id: 'child-7' })])]);
		expect(fleet.labelOf('child-7')).toBe('web-2');
	});

	it('renders nothing for a chat without plans', async () => {
		vi.spyOn(api, 'fleetPlans').mockResolvedValue([]);
		comp = mount(PlanLanes, { target: document.body, props: { threadId: 'th1', every: 20 } });
		flushSync();
		await tick();
		await new Promise((r) => setTimeout(r, 40));
		expect(document.querySelector('[data-testid="plan-lanes"]')).toBeNull();
	});

	it('keeps a fresh plan whose lanes never started (its error shows); drops finished ones after an hour', async () => {
		const now = Math.floor(Date.now() / 1000);
		vi.spyOn(api, 'fleetPlans').mockResolvedValue([
			plan([lane({ task_id: '', node_id: '', status: 'failed', error: 'Could not start: server offline' })], { id: 'never', created_at: now }),
			plan([lane({ task_id: '', node_id: '', status: 'failed', error: 'Could not start' })], { id: 'never-old', created_at: now - 7200 }),
			plan([lane({ status: 'done' })], { id: 'old', created_at: now - 7200 }),
			plan([lane({ status: 'done' })], { id: 'recent', created_at: now - 60 })
		]);
		comp = mount(PlanLanes, { target: document.body, props: { threadId: 'th1', every: 20 } });
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('[data-testid="plan-lanes"]')).not.toBeNull());
		const ids = [...document.querySelectorAll<HTMLElement>('[data-testid="plan-lanes"]')].map((e) => e.dataset.plan);
		expect(ids).toEqual(['never', 'recent']);
	});

	it('times a plan from the end of the run that started it, not from when it was created', async () => {
		const now = Math.floor(Date.now() / 1000);
		live.tasks['par-1'] = { id: 'par-1', status: 'done', finished_at: now - 120 } as never;
		live.tasks['par-2'] = { id: 'par-2', status: 'running' } as never;
		vi.spyOn(api, 'fleetPlans').mockResolvedValue([
			plan([lane({ status: 'done' })], { id: 'long', created_at: now - 7200, parent_task_id: 'par-1' }),
			plan([lane({ status: 'done' })], { id: 'busy', created_at: now - 9000, parent_task_id: 'par-2' })
		]);
		comp = mount(PlanLanes, { target: document.body, props: { threadId: 'th1', every: 20 } });
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('[data-testid="plan-lanes"]')).not.toBeNull());
		const ids = [...document.querySelectorAll<HTMLElement>('[data-testid="plan-lanes"]')].map((e) => e.dataset.plan);
		expect(ids).toEqual(['long', 'busy']);
		delete live.tasks['par-1'];
		delete live.tasks['par-2'];
	});
});

describe('ApprovalCard from a delegated task', () => {
	const row: ApprovalRow = { approval_id: 'a1', summary: 'Run: systemctl restart nginx', status: 'pending' } as ApprovalRow;
	const task = (over: Partial<Task>): Task =>
		({ id: 'child-1', thread_id: 'th1', node_id: 'n3', title: 't', status: 'waiting', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, ...over }) as Task;

	it('says which server asks when the task was handed to a server', () => {
		live.tasks = { 'child-1': task({ parent_task_id: 'cloud-1' }) };
		comp = mount(ApprovalCard, { target: document.body, props: { taskId: 'child-1', approval: row } });
		flushSync();
		expect(document.querySelector('[data-testid="approval-asker"]')?.textContent).toBe('vps-3 asks');
		expect(document.querySelector('[data-testid="approval"]')?.getAttribute('data-child-task')).toBe('child-1');
	});

	it('shows no asker on an ordinary top-level task', () => {
		live.tasks = { 'child-1': task({}) };
		comp = mount(ApprovalCard, { target: document.body, props: { taskId: 'child-1', approval: row } });
		flushSync();
		expect(document.querySelector('[data-testid="approval-asker"]')).toBeNull();
	});
});
