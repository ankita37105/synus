// Agent panel components (docs/agent-panel-contract.md section 8), against the real agents store.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import AgentsChip from './AgentsChip.svelte';
import AgentsPanel from './AgentsPanel.svelte';
import AgentCard from './AgentCard.svelte';
import AgentControls from './AgentControls.svelte';
import AgentDetail from './AgentDetail.svelte';
import MergedSummary from './MergedSummary.svelte';
import SpawnAgentModal from './SpawnAgentModal.svelte';
import { disabledReason, fmtCost, fmtTokens, monogram } from './meta';
import { agents, agentsPanel } from '$lib/state/agents.svelte';
import { live } from '$lib/state/live.svelte';
import { api } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';
import type { SubAgent, Task } from '$lib/api/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown): StoredEvent => ({ seqId: ++seq, threadId: 't1', kind, payload, createdAt: 1000 + seq });
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'n1', title: 'Do the SEO for abc.com', status: 'running', mode: 'fast', model: 'gpt-x', started_at: 1, steps_done: 0, ...over
});
const agent = (over: Partial<SubAgent> = {}): SubAgent => ({
	id: 'a1', task_id: 'k1', parent_id: null, kind: 'hermes', name: 'Agent 1', role: 'leaf', goal: 'Crawl the site', status: 'running',
	current_step: 'Fetching sitemap', steps: [], started_at: Date.now() - 5000, ended_at: null, tokens_in: 1200, tokens_out: 300, cost_usd: 0.02,
	model: 'gpt-x', summary: '', output: '', files: [], pending_approval: null, retry_of: null, attempt: 1, user_spawned: false,
	can: ['message', 'pause', 'stop'], ...over
});
const spawn = (a: SubAgent) => agents.apply(E('agent_spawned', { task_id: a.task_id, agent: a }));

let comps: ReturnType<typeof mount>[] = [];
function show<P extends Record<string, unknown>>(C: any, props: P) {
	const c = mount(C, { target: document.body, props });
	comps.push(c);
	flushSync();
	return c;
}
const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const $$ = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];

beforeEach(() => {
	// jsdom has no Web Animations; svelte transitions call element.animate
	if (!Element.prototype.animate)
		Element.prototype.animate = function () {
			// finishes on the next tick so outros (closing dialogs) complete
			const a = { cancel() {}, finish() {}, onfinish: null as null | (() => void), play() {}, pause() {}, currentTime: 0 };
			setTimeout(() => a.onfinish?.(), 0);
			return a as unknown as Animation;
		};
	live.reset();
	live.setTasks([task()]);
});
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	live.reset();
});

describe('meta helpers', () => {
	it('formats tokens, cost and monograms', () => {
		expect(fmtTokens(950)).toBe('950');
		expect(fmtTokens(1500)).toBe('1.5k');
		expect(fmtTokens(2_300_000)).toBe('2.3M');
		expect(fmtCost(undefined)).toBe('');
		expect(fmtCost(0.004)).toBe('<$0.01');
		expect(fmtCost(1.234)).toBe('$1.23');
		expect(monogram('Agent 7')).toBe('7');
		expect(monogram('Keyword research')).toBe('KR');
	});
	it('explains why a control is unavailable', () => {
		const ctx = { supported: true, taskOpen: true };
		expect(disabledReason(agent(), 'pause', ctx)).toBeNull();
		expect(disabledReason(agent(), 'retry', ctx)).toMatch(/finished/);
		expect(disabledReason(agent({ can: [] }), 'pause', ctx)).toMatch(/Update Synus/);
		expect(disabledReason(agent(), 'retry', { supported: true, taskOpen: false })).toMatch(/task has finished/);
		expect(disabledReason(agent({ kind: 'task', can: ['stop'] }), 'pause', ctx)).toMatch(/only be stopped/);
	});
});

describe('AgentsChip', () => {
	it('renders nothing without agents, then counts and the needs-you dot', async () => {
		show(AgentsChip, { taskId: 'k1' });
		expect($('[data-testid="agents-chip"]')).toBeNull();
		spawn(agent());
		spawn(agent({ id: 'a2', name: 'Agent 2', status: 'waiting' }));
		flushSync();
		const chip = $('[data-testid="agents-chip"]')!;
		expect(chip.textContent).toContain('2 agents · 1 running · 1 needs you');
		expect(chip.dataset.needs).toBe('1');
		chip.click();
		expect(agentsPanel.open).toBe(true);
		expect(agentsPanel.taskId).toBe('k1');
	});
});

describe('AgentControls', () => {
	it('greys out what agent.can forbids, with a reason, and calls the store for the rest', async () => {
		const pause = vi.spyOn(agents, 'pause').mockResolvedValue(true);
		spawn(agent());
		show(AgentControls, { taskId: 'k1', agent: agents.get('k1', 'a1')! });
		const btn = (a: string) => $(`[data-action="${a}"]`)!;
		expect(btn('retry').getAttribute('aria-disabled')).toBe('true');
		expect(btn('retry').title).toMatch(/finished/);
		btn('retry').click();
		expect($('[role="dialog"]')).toBeNull();
		btn('pause').click();
		expect(pause).toHaveBeenCalledWith('k1', 'a1');
	});

	it('confirms Stop before calling agents.stop', async () => {
		const stop = vi.spyOn(agents, 'stop').mockResolvedValue(true);
		spawn(agent());
		show(AgentControls, { taskId: 'k1', agent: agents.get('k1', 'a1')! });
		$('[data-action="stop"]')!.click();
		flushSync();
		await tick();
		expect(stop).not.toHaveBeenCalled();
		const confirm = $$('[role="dialog"] button').find((b) => b.textContent?.includes('Stop agent'))!;
		confirm.click();
		await vi.waitFor(() => expect(stop).toHaveBeenCalledWith('k1', 'a1'));
	});

	it('takes its open dialog along when it is destroyed', async () => {
		spawn(agent());
		const c = show(AgentControls, { taskId: 'k1', agent: agents.get('k1', 'a1')! });
		$('[data-action="stop"]')!.click();
		flushSync();
		expect($('[role="dialog"]')).not.toBeNull();
		unmount(c);
		comps = comps.filter((x) => x !== c);
		expect($('[role="dialog"]')).toBeNull();
	});

	it('offers Resume on a paused agent', () => {
		spawn(agent({ status: 'paused', can: ['resume', 'stop', 'message'] }));
		show(AgentControls, { taskId: 'k1', agent: agents.get('k1', 'a1')! });
		expect($('[data-action="resume"]')!.dataset.allowed).toBe('true');
		expect($('[data-action="pause"]')).toBeNull();
	});
});

describe('AgentCard', () => {
	it('shows name, status, current step and tokens, and opens on click', () => {
		const onselect = vi.fn();
		spawn(agent());
		show(AgentCard, { agent: agents.get('k1', 'a1')!, onselect });
		const card = $('[data-testid="agent-card"]')!;
		expect(card.dataset.status).toBe('running');
		expect(card.textContent).toContain('Agent 1');
		expect(card.textContent).toContain('Running');
		expect($('[data-testid="agent-current"]')!.textContent).toContain('Fetching sitemap');
		expect(card.textContent).toContain('1.5k tok');
		card.querySelector<HTMLButtonElement>('button')!.click();
		expect(onselect).toHaveBeenCalled();
	});
});

describe('AgentsPanel', () => {
	beforeEach(() => {
		spawn(agent());
		spawn(agent({ id: 'a2', name: 'Agent 2', goal: 'Keyword research', status: 'waiting', current_step: '' }));
		spawn(agent({ id: 'a3', name: 'Agent 3', goal: 'Backlink audit', status: 'failed', error: 'timeout', can: ['retry'] }));
	});

	it('groups by status, filters and searches', () => {
		show(AgentsPanel, { taskId: 'k1', layout: 'full', onclose: () => {} });
		expect($$('[data-testid="agent-card"]').length).toBe(3);
		// "Needs you" group comes first
		expect($$('[data-testid="agent-card"]')[0]!.dataset.agentId).toBe('a2');
		$('[data-testid="agents-filter-failed"]')!.click();
		flushSync();
		expect($$('[data-testid="agent-card"]').map((c) => c.dataset.agentId)).toEqual(['a3']);
		$('[data-testid="agents-filter-all"]')!.click();
		const search = $('[data-testid="agents-search"]') as HTMLInputElement;
		search.value = 'keyword';
		search.dispatchEvent(new Event('input'));
		flushSync();
		expect($$('[data-testid="agent-card"]').map((c) => c.dataset.agentId)).toEqual(['a2']);
	});

	it('opens a detail, and Escape goes back then closes', async () => {
		const onclose = vi.fn();
		show(AgentsPanel, { taskId: 'k1', layout: 'side', onclose });
		$$('[data-testid="agent-row"] button')[0]!.click();
		flushSync();
		expect($('[data-testid="agent-detail"]')!.dataset.agentId).toBe('a2');
		$('[data-testid="agent-detail"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		flushSync();
		expect($('[data-testid="agent-detail"]')).toBeNull();
		$('[data-testid="agents-panel"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		expect(onclose).toHaveBeenCalled();
	});

	it('pause all calls the store; stop all asks first', async () => {
		const pauseAll = vi.spyOn(agents, 'pauseAll').mockResolvedValue(true);
		const stopAll = vi.spyOn(agents, 'stopAll').mockResolvedValue(true);
		show(AgentsPanel, { taskId: 'k1', layout: 'side', onclose: () => {} });
		$('[data-testid="agents-pause-all"]')!.click();
		expect(pauseAll).toHaveBeenCalledWith('k1');
		$('[data-testid="agents-stop-all"]')!.click();
		flushSync();
		expect(stopAll).not.toHaveBeenCalled();
		$$('[role="dialog"] button').find((b) => b.textContent?.includes('Stop all agents'))!.click();
		await vi.waitFor(() => expect(stopAll).toHaveBeenCalledWith('k1'));
	});

	it('keeps a card (and its open dialog) when the agent changes status group', async () => {
		show(AgentsPanel, { taskId: 'k1', layout: 'full', onclose: () => {} });
		const card = $('[data-agent-id="a1"]')!;
		card.querySelector<HTMLElement>('[data-action="stop"]')!.click();
		flushSync();
		agents.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'done', summary: 'ok', ended_at: Date.now(), tokens_in: 1, tokens_out: 1, files: [] }));
		flushSync();
		expect($('[data-agent-id="a1"]')).toBe(card);
		$$('[role="dialog"] button').find((b) => b.textContent?.trim() === 'Cancel')!.click();
		flushSync();
		await vi.waitFor(() => expect($('[role="dialog"]')).toBeNull());
	});

	it('announces status changes once each', async () => {
		show(AgentsPanel, { taskId: 'k1', layout: 'side', onclose: () => {} });
		const ann = () => $('[data-testid="agents-announcer"]')!.textContent;
		expect(ann()).toBe('');
		agents.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'done', summary: 'ok', ended_at: Date.now(), tokens_in: 1, tokens_out: 1, files: [] }));
		flushSync();
		expect(ann()).toBe('Agent 1 finished.');
	});

	it('disables bulk controls with a reason when the runtime is unsupported', () => {
		agents.supported.k1 = false;
		show(AgentsPanel, { taskId: 'k1', layout: 'side', onclose: () => {} });
		expect($('[data-testid="agents-unsupported"]')).not.toBeNull();
		const p = $('[data-testid="agents-pause-all"]')!;
		expect(p.getAttribute('aria-disabled')).toBe('true');
		expect(p.title).toMatch(/cannot be controlled/);
	});

	it('shows the merged summary when the task is final', () => {
		live.reset();
		live.setTasks([task({ status: 'done', finished_at: 5 })]);
		spawn(agent({ status: 'done', summary: 'Crawled 120 pages\nmore', files: [{ path: 'seo/audit.md', action: 'written' }] }));
		live.messages.t1 = [{ id: 'm1', thread_id: 't1', role: 'assistant', content: 'All SEO work merged.', task_id: 'k1', created_at: 9 }];
		show(AgentsPanel, { taskId: 'k1', layout: 'full', onclose: () => {} });
		expect($('[data-testid="merged-final"]')!.textContent).toContain('All SEO work merged.');
		const row = $('[data-testid="merged-row"]')!;
		expect(row.textContent).toContain('Crawled 120 pages');
		expect(row.textContent).toContain('audit.md');
	});
});

describe('AgentDetail', () => {
	it('renders steps, output and log tabs, and sends a message', async () => {
		const message = vi.spyOn(agents, 'message').mockResolvedValue(true);
		spawn(agent());
		agents.apply(E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: 's1', title: 'Fetch', state: 'done', tool: 'web_fetch', detail: 'https://abc.com', started_at: 1, elapsed_ms: 1200 } }));
		agents.apply(E('agent_message', { task_id: 'k1', agent_id: 'a1', line: { role: 'agent', text: 'Found 120 pages', at: 2 } }));
		show(AgentDetail, { taskId: 'k1', agentId: 'a1', onback: () => {} });
		expect($$('[data-testid="agent-step"]').length).toBe(1);
		$$('[role="tab"]').find((t) => t.textContent?.startsWith('Output'))!.click();
		flushSync();
		expect($('[data-testid="agent-output"]')!.textContent).toContain('Found 120 pages');
		$$('[role="tab"]').find((t) => t.textContent?.startsWith('Log'))!.click();
		flushSync();
		expect($('[data-testid="agent-log"]')!.textContent).toContain('Found 120 pages');
		const box = $('[data-agent-message="a1"]') as HTMLTextAreaElement;
		box.value = 'Focus on product pages';
		box.dispatchEvent(new Event('input'));
		flushSync();
		box.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		await vi.waitFor(() => expect(message).toHaveBeenCalledWith('k1', 'a1', 'Focus on product pages'));
	});

	it('answers an inline approval through agents.answer', async () => {
		const answer = vi.spyOn(agents, 'answer').mockResolvedValue(true);
		spawn(agent({ status: 'waiting', pending_approval: 'ap1' }));
		live.approvals.k1 = [{ approval_id: 'ap1', summary: 'Submit sitemap to Search Console?', agent_id: 'a1', status: 'pending' }];
		show(AgentDetail, { taskId: 'k1', agentId: 'a1', onback: () => {} });
		const card = $('[data-testid="agent-approval"]')!;
		expect(card.textContent).toContain('Submit sitemap');
		[...card.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Approve')!.click();
		expect(answer).toHaveBeenCalledWith('k1', 'ap1', 'once');
	});

	it('explains why messages are off', () => {
		spawn(agent({ status: 'done', can: ['retry'] }));
		show(AgentDetail, { taskId: 'k1', agentId: 'a1', onback: () => {} });
		expect($('[data-testid="agent-message-form"]')!.textContent).toMatch(/finished/);
	});
});

describe('SpawnAgentModal', () => {
	it('prefills the goal and model on retry and calls agents.retry with only what changed', async () => {
		const retry = vi.spyOn(agents, 'retry').mockResolvedValue(agent({ id: 'a9', name: 'Agent 9', attempt: 2, retry_of: 'a1' }));
		spawn(agent({ status: 'failed', can: ['retry'], model: 'gpt-x' }));
		show(SpawnAgentModal, { taskId: 'k1', retryOf: agents.get('k1', 'a1')!, open: true, onclose: () => {} });
		await tick();
		const goal = $('[role="dialog"] textarea') as HTMLTextAreaElement;
		expect(goal.value).toBe('Crawl the site');
		expect(($('[data-testid="spawn-model"]') as HTMLInputElement).value).toBe('gpt-x');
		goal.value = 'Crawl only /blog';
		goal.dispatchEvent(new Event('input'));
		flushSync();
		$$('[role="dialog"] button').find((b) => b.textContent?.includes('Retry agent'))!.click();
		await vi.waitFor(() => expect(retry).toHaveBeenCalledWith('k1', 'a1', { goal: 'Crawl only /blog' }));
		await vi.waitFor(() => expect(agentsPanel.selectedId).toBe('a9'));
	});

	it('refuses to spawn on a finished task and says why', async () => {
		const spawnSpy = vi.spyOn(agents, 'spawn');
		live.reset();
		live.setTasks([task({ status: 'done' })]);
		show(SpawnAgentModal, { taskId: 'k1', open: true, onclose: () => {} });
		await tick();
		expect($('[data-testid="spawn-finished"]')).not.toBeNull();
		$$('[role="dialog"] button').find((b) => b.textContent?.includes('Start agent'))!.click();
		expect(spawnSpy).not.toHaveBeenCalled();
	});

	it('validates the model name', async () => {
		const spawnSpy = vi.spyOn(agents, 'spawn');
		show(SpawnAgentModal, { taskId: 'k1', open: true, onclose: () => {} });
		await tick();
		const goal = $('[role="dialog"] textarea') as HTMLTextAreaElement;
		goal.value = 'Audit schema';
		goal.dispatchEvent(new Event('input'));
		const model = $('[data-testid="spawn-model"]') as HTMLInputElement;
		model.value = 'bad model!';
		model.dispatchEvent(new Event('input'));
		flushSync();
		$$('[role="dialog"] button').find((b) => b.textContent?.includes('Start agent'))!.click();
		expect(spawnSpy).not.toHaveBeenCalled();
		expect($('[role="dialog"]')!.textContent).toMatch(/Letters, digits/);
	});
});

void api;
void MergedSummary;
