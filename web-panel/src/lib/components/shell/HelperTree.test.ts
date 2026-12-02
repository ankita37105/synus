// HelperTree: only working and failed helpers, per-helper dismiss, "Clear all failed", links to the
// live work view, and the hub calls behind them.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import HelperTree from './HelperTree.svelte';
import { api } from '$lib/api';
import { app } from '$lib/state/app.svelte';
import { bots } from '$lib/state/bots.svelte';
import { live } from '$lib/state/live.svelte';
import { agents } from '$lib/state/agents.svelte';
import { helpers } from '$lib/state/helpers.svelte';
import type { StoredEvent } from '$lib/sync/types';
import type { SubAgent, Task } from '$lib/api/types';

let comps: ReturnType<typeof mount>[] = [];
let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown): StoredEvent => ({ seqId: ++seq, threadId: 't1', kind, payload, createdAt: 1000 + seq });
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'n1', title: 'Main run', status: 'running', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, ...over
});
const child = (id: string, status: Task['status'], over: Partial<Task> = {}): Task =>
	task({ id, parent_task_id: 'k1', title: `Helper ${id}`, status, started_at: 2, ...over });
const sub = (over: Partial<SubAgent> = {}): SubAgent => ({
	id: 'a1', task_id: 'k1', parent_id: null, kind: 'hermes', name: 'Agent 1', role: '', goal: 'Crawl', status: 'running', current_step: '', steps: [],
	started_at: 1, ended_at: null, tokens_in: 0, tokens_out: 0, model: 'm', summary: '', output: '', files: [], pending_approval: null,
	retry_of: null, attempt: 1, user_spawned: false, can: [], ...over
});
const mkBot = (id: string, dm = 'dm1') =>
	({
		id, handle: id, name: id.toUpperCase(), label: '', instructions: '', avatar: { shape: 'orb', color: 3 }, folder_id: null, pinned: false, hidden: false,
		sort: 0, model: '', node_id: '', notify: true, is_default: id === 'b1', dm_thread_id: dm, memory_policy: 'shared+private', created_at: 1, updated_at: 1, archived_at: null
	}) as any;

const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
const all = (id: string) => [...document.querySelectorAll<HTMLElement>(`[data-testid="${id}"]`)];
const flush = async () => {
	flushSync();
	await tick();
	flushSync();
};
const render = async (props: { botId?: string; projectId?: string } = { botId: 'b1' }) => {
	comps.push(mount(HelperTree, { target: document.body, props }));
	await flush();
};
const cleanup = () => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
};

beforeEach(() => {
	localStorage.clear();
	live.reset();
	helpers.reset();
	bots.list = [mkBot('b1'), mkBot('b2', 'dm2')];
	app.threads = [
		{ id: 't1', bot_id: 'b1', title: 'Chat', kind: 'chat', updated_at: 1, project_id: 'p1' } as any,
		{ id: 't2', bot_id: 'b2', title: 'Other bot', kind: 'chat', updated_at: 1, project_id: 'p2' } as any
	];
	live.tasks = { k1: task() };
});
afterEach(() => {
	cleanup();
	bots.list = [];
	app.threads = [];
	vi.restoreAllMocks();
});

describe('HelperTree', () => {
	it('lists working and failed helpers only, never finished ones', async () => {
		live.tasks = { k1: task(), c1: child('c1', 'running'), c2: child('c2', 'done'), c3: child('c3', 'failed', { error: 'boom' }) };
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: sub({ id: 'h1', name: 'Agent 1', status: 'running' }) }));
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: sub({ id: 'h2', name: 'Agent 2', status: 'done' }) }));
		await render();
		expect(all('helper-row').map((r) => r.dataset.status)).toEqual(['running', 'running', 'failed']);
		expect(document.body.textContent).not.toContain('Agent 2');
		expect(document.body.textContent).not.toContain('Helper c2');
		// only the failed one has a dismiss button
		expect(all('helper-dismiss')).toHaveLength(1);
		expect(q('helper-dismiss')?.getAttribute('aria-label')).toBe('Dismiss Helper c3');
	});

	it('renders nothing when there is nothing to show', async () => {
		live.tasks = { k1: task({ status: 'done' }), c2: child('c2', 'done') };
		await render();
		expect(q('helper-tree')).toBeNull();
	});

	it('scopes to the bot and to the project', async () => {
		live.tasks = {
			k1: task(),
			c1: child('c1', 'running'),
			k2: task({ id: 'k2', thread_id: 't2' }),
			c9: child('c9', 'running', { parent_task_id: 'k2', thread_id: 't2' })
		};
		await render({ botId: 'b1' });
		expect(all('helper-row')).toHaveLength(1);
		cleanup();
		await render({ projectId: 'p2' });
		expect(all('helper-row')).toHaveLength(1);
		expect(all('helper-row')[0]!.querySelector('a')!.getAttribute('href')).toBe('/b/b2/live/c9');
	});

	it('links a child task and a subagent to the live work view', async () => {
		live.tasks = { k1: task(), c1: child('c1', 'running') };
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: sub({ id: 'h1', status: 'running' }) }));
		await render();
		const hrefs = all('helper-row').map((r) => r.querySelector('a')!.getAttribute('href'));
		expect(hrefs).toContain('/b/b1/live/c1');
		expect(hrefs).toContain('/b/b1/live/k1?agent=h1');
	});

	it('the x dismisses a failed helper on the hub and hides it', async () => {
		live.tasks = { k1: task(), c3: child('c3', 'failed') };
		const spy = vi.spyOn(api, 'dismissTask').mockResolvedValue({ dismissed: 1, task_ids: ['c3'] });
		await render();
		q('helper-dismiss')!.click();
		await flush();
		expect(spy).toHaveBeenCalledWith('c3');
		expect(q('helper-tree')).toBeNull();
	});

	it('puts the helper back when the hub refuses', async () => {
		live.tasks = { k1: task(), c3: child('c3', 'failed') };
		vi.spyOn(api, 'dismissTask').mockRejectedValue(new Error('nope'));
		await render();
		q('helper-dismiss')!.click();
		await flush();
		await flush();
		expect(all('helper-row')).toHaveLength(1);
	});

	it('Delete on a focused failed helper dismisses it', async () => {
		live.tasks = { k1: task(), c3: child('c3', 'failed') };
		const spy = vi.spyOn(api, 'dismissTask').mockResolvedValue({ dismissed: 1, task_ids: ['c3'] });
		await render();
		all('helper-row')[0]!.querySelector('a')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true, cancelable: true }));
		await flush();
		expect(spy).toHaveBeenCalledWith('c3');
	});

	it('Clear all failed calls the hub once per chat and keeps working helpers', async () => {
		live.tasks = { k1: task(), c1: child('c1', 'running'), c3: child('c3', 'failed'), c4: child('c4', 'failed') };
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: sub({ id: 'h5', name: 'Agent 5', status: 'failed', error: 'x' }) }));
		const spy = vi.spyOn(api, 'dismissHelpers').mockResolvedValue({ dismissed: 2, task_ids: ['c3', 'c4'] });
		await render();
		expect(q('helper-clear-failed')?.textContent).toContain('3');
		q('helper-clear-failed')!.click();
		await flush();
		expect(spy).toHaveBeenCalledTimes(1);
		expect(spy).toHaveBeenCalledWith('t1', 'failed');
		expect(all('helper-row')).toHaveLength(1);
		expect(all('helper-row')[0]!.dataset.status).toBe('running');
		expect(q('helper-clear-failed')).toBeNull();
		// the subagent row stays dismissed after a reload
		expect(JSON.parse(localStorage.getItem('synus.helpers.dismissed') ?? '[]')).toEqual(['k1/h5']);
	});

	it('a task_dismissed event from another tab removes the helper', async () => {
		live.tasks = { k1: task(), c3: child('c3', 'failed') };
		await render();
		expect(all('helper-row')).toHaveLength(1);
		live.apply(E('task_dismissed', { thread_id: 't1', task_ids: ['c3'] }));
		await flush();
		expect(q('helper-tree')).toBeNull();
	});

	it('labels the region and uses real buttons', async () => {
		live.tasks = { k1: task(), c3: child('c3', 'failed') };
		await render();
		expect(q('helper-tree')?.getAttribute('aria-label')).toBe('Helpers');
		expect(q('helper-clear-failed')?.tagName).toBe('BUTTON');
		expect(q('helper-dismiss')?.tagName).toBe('BUTTON');
	});
});
