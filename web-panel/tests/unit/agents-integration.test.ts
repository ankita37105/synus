// Agent panel wiring in the existing task UI (docs/agent-panel-contract.md section 9):
// TaskBlock shows the chip + compact agent cards (first 4 + "Show all N"), falls back to the
// legacy SubAgentCard list, and SubAgentCard's Open button opens the panel.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount, tick } from 'svelte';
import TaskBlock, { INLINE_AGENTS } from '$lib/components/TaskBlock.svelte';
import SubAgentCard from '$lib/components/SubAgentCard.svelte';
import { api } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';
import type { SubAgent, Task } from '$lib/api/types';
import { agents, agentsPanel } from '$lib/state/agents.svelte';
import { live } from '$lib/state/live.svelte';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown): StoredEvent => ({ seqId: ++seq, threadId: 't1', kind, payload, createdAt: 1000 + seq });
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'n1', title: 'Do the SEO for abc.com', status: 'running', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, ...over
});
const agent = (over: Partial<SubAgent> = {}): SubAgent => ({
	id: 'a1', task_id: 'k1', parent_id: null, kind: 'hermes', name: 'Agent 1', role: 'leaf', goal: 'Crawl', status: 'running', current_step: '', steps: [],
	started_at: 5, ended_at: null, tokens_in: 0, tokens_out: 0, model: 'm', summary: '', output: '', files: [], pending_approval: null, retry_of: null,
	attempt: 1, user_spawned: false, can: ['message', 'pause', 'stop'], ...over
});

let comp: ReturnType<typeof mount> | undefined;
const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const $$ = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];

beforeEach(() => {
	live.reset();
	agents.reset();
	live.tasks = { k1: task() };
	vi.spyOn(api, 'agents').mockResolvedValue({ agents: [], supported: true, all_paused: false });
});
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	agents.reset();
	live.reset();
});

function spawn(n: number) {
	for (let i = 1; i <= n; i++) agents.apply(E('agent_spawned', { task_id: 'k1', agent: agent({ id: `a${i}`, name: `Agent ${i}`, goal: `Goal ${i}` }) }));
}

describe('TaskBlock agents', () => {
	it('shows the chip, the first 4 agents and Show all N; loads the agents once', async () => {
		spawn(6);
		comp = mount(TaskBlock, { target: document.body, props: { taskId: 'k1' } });
		flushSync();
		await tick();
		expect($('[data-testid="agents-chip"]')?.textContent).toContain('6 agents');
		const grid = $('[data-testid="task-agents"]');
		expect(grid).not.toBeNull();
		expect(grid!.textContent).toContain('Agent 1');
		expect(grid!.textContent).toContain(`Agent ${INLINE_AGENTS}`);
		expect(grid!.textContent).not.toContain(`Agent ${INLINE_AGENTS + 1}`);
		expect($('[data-testid="agents-show-all"]')?.textContent).toContain('Show all 6 agents');
		expect($$('[data-testid="subagent-card"]')).toHaveLength(0);
		expect(api.agents).toHaveBeenCalledTimes(1);

		$('[data-testid="agents-show-all"]')!.click();
		flushSync();
		expect(agentsPanel.open).toBe(true);
		expect(agentsPanel.taskId).toBe('k1');
		expect(agentsPanel.selectedId).toBeNull();
	});

	it('no Show all with 4 or fewer agents; the chip opens the panel', async () => {
		spawn(2);
		comp = mount(TaskBlock, { target: document.body, props: { taskId: 'k1' } });
		flushSync();
		await tick();
		expect($('[data-testid="agents-show-all"]')).toBeNull();
		$('[data-testid="agents-chip"]')!.click();
		flushSync();
		expect(agentsPanel.open && agentsPanel.taskId === 'k1').toBe(true);
	});

	it('renders nothing extra for a task without agents', async () => {
		comp = mount(TaskBlock, { target: document.body, props: { taskId: 'k1' } });
		flushSync();
		await tick();
		expect($('[data-testid="agents-chip"]')).toBeNull();
		expect($('[data-testid="task-agents"]')).toBeNull();
		expect(api.agents).not.toHaveBeenCalled();
	});
});

describe('SubAgentCard', () => {
	it('has no Open button without onopen', () => {
		comp = mount(SubAgentCard, { target: document.body, props: { sub: { id: 's1', goal: 'Lane', state: 'running', text: '' } } });
		flushSync();
		expect($('[data-testid="subagent-open"]')).toBeNull();
	});
	it('Open calls onopen and does not toggle the tail', () => {
		const onopen = vi.fn();
		comp = mount(SubAgentCard, { target: document.body, props: { sub: { id: 's1', goal: 'Lane', state: 'done', text: 'tail' }, onopen } });
		flushSync();
		$('[data-testid="subagent-open"]')!.click();
		flushSync();
		expect(onopen).toHaveBeenCalledTimes(1);
		expect(document.body.textContent).not.toContain('tail');
	});
});

describe('PlanLanes Open', () => {
	it('opens the parent task panel on the lane task when the parent is known', async () => {
		const { default: PlanLanes } = await import('$lib/components/PlanLanes.svelte');
		live.tasks = { k1: task(), t1: task({ id: 't1', parent_task_id: 'k1', title: 'web-1 job' }), t2: task({ id: 't2', title: 'loose' }) };
		vi.spyOn(api, 'fleetPlans').mockResolvedValue([
			{ id: 'p1', thread_id: 't1', status: 'running', created_at: 1, lanes: [
				{ plan_id: 'p1', label: 'web-1', target: 'web-1', task_id: 't1', attempt: 1, node_id: 'n1', status: 'running', steps_done: 0 },
				{ plan_id: 'p1', label: 'web-2', target: 'web-2', task_id: 't2', attempt: 1, node_id: 'n1', status: 'running', steps_done: 0 }
			] }
		]);
		comp = mount(PlanLanes, { target: document.body, props: { threadId: 't1', every: 50 } });
		flushSync();
		await vi.waitFor(() => expect($$('[data-testid="lane"]')).toHaveLength(2));
		const opens = $$('[data-testid="subagent-open"]');
		expect(opens).toHaveLength(1);
		opens[0]!.click();
		flushSync();
		expect(agentsPanel.taskId).toBe('k1');
		expect(agentsPanel.selectedId).toBe('t1');
	});
});
