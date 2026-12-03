// The live work view, against the real live / agents stores (no hub).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import AgentLiveView from './AgentLiveView.svelte';
import { agents } from '$lib/state/agents.svelte';
import { live } from '$lib/state/live.svelte';
import { api } from '$lib/api';
import type { StoredEvent } from '$lib/sync/types';
import type { SubAgent, Task } from '$lib/api/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown): StoredEvent => ({ seqId: ++seq, threadId: 't1', kind, payload, createdAt: 1000 + seq });
const task = (over: Partial<Task> = {}): Task => ({
	id: 'k1', thread_id: 't1', node_id: 'n1', title: 'Build the game', status: 'running', mode: 'fast', model: 'gpt-x', started_at: Date.now() - 4000, steps_done: 0, ...over
});
const j = (o: unknown) => JSON.stringify(o);
const step = (id: string, over: Record<string, unknown> = {}) =>
	live.apply(E('step', { task_id: 'k1', step_id: id, title: id, state: 'done', elapsed_ms: 1500, ...over }));

let comps: ReturnType<typeof mount>[] = [];
function show(props: Record<string, unknown>) {
	const c = mount(AgentLiveView, { target: document.body, props: props as { taskId: string } });
	comps.push(c);
	flushSync();
	return c;
}
const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const $$ = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];

beforeEach(() => {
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

describe('AgentLiveView: the bot run', () => {
	it('shows the header, status, the Now line and one row per step with its kind', () => {
		step('s1', { tool: 'web_search', detail: j({ query: 'tetris' }), result: '5 results' });
		step('s2', { state: 'running', tool: 'terminal', detail: j({ command: 'npm test' }), elapsed_ms: 0 });
		show({ taskId: 'k1' });
		expect($('[data-testid="live-status"]')!.textContent).toContain('Running');
		expect($('[data-testid="live-now-text"]')!.textContent).toBe('Running: npm test');
		expect($('[data-testid="live-now-text"]')!.getAttribute('aria-live')).toBe('polite');
		const rows = $$('[data-testid="live-step"]');
		expect(rows.map((r) => r.dataset.kind)).toEqual(['search', 'command']);
		expect($('[data-testid="live-model"]')!.textContent).toContain('gpt-x');
		expect($('[data-testid="live-stop"]')).not.toBeNull();
	});

	it('opens the newest step: the command with its output in a terminal box', () => {
		step('s1', { tool: 'terminal', detail: j({ command: 'npm test' }), result: 'ok\n12 passed' });
		show({ taskId: 'k1' });
		const term = $('[data-testid="live-terminal"]')!;
		expect(term.textContent).toContain('npm test');
		expect(term.textContent).toContain('12 passed');
	});

	it('waits for output while a command runs, and never prints a login step\'s arguments', () => {
		step('s1', { state: 'running', tool: 'terminal', detail: j({ command: 'sleep 9' }), elapsed_ms: 0 });
		show({ taskId: 'k1' });
		expect($('[data-testid="live-terminal"]')!.textContent).toContain('Waiting for output');
		unmount(comps.pop()!);
		document.body.innerHTML = '';
		step('s2', { tool: 'browser_vault', detail: j({ action: 'login', url: 'https://x.com', password: 'hunter2' }) });
		show({ taskId: 'k1' });
		expect(document.body.textContent).not.toContain('hunter2');
	});

	it('streams a running command\'s output, then shows the final output when it ends', () => {
		step('s1', { state: 'running', tool: 'terminal', detail: j({ command: 'npm install' }), elapsed_ms: 0 });
		show({ taskId: 'k1' });
		const out = (text: string) => live.apply({ seqId: 0, threadId: 't1', kind: 'step_output', payload: { task_id: 'k1', step_id: 's1', text }, createdAt: 1 });
		out('fetching metadata\n');
		flushSync();
		let term = $('[data-testid="live-terminal"]')!;
		expect(term.textContent).toContain('fetching metadata');
		expect(term.textContent).not.toContain('Waiting for output');
		out('added 120 packages\n');
		flushSync();
		expect($('[data-testid="live-terminal"]')!.textContent).toContain('added 120 packages');
		step('s1', { state: 'done', tool: 'terminal', result: 'up to date in 2m' });
		flushSync();
		term = $('[data-testid="live-terminal"]')!;
		expect(term.textContent).toContain('up to date in 2m');
		expect(term.textContent).not.toContain('fetching metadata');
	});

	it('lists files touched, with the edit stat', () => {
		step('s1', { tool: 'write_file', detail: j({ path: 'src/a.ts', content: 'a\nb\n' }) });
		step('s2', { tool: 'patch', detail: j({ path: 'src/b.ts', old_string: 'x', new_string: 'y\nz' }) });
		show({ taskId: 'k1' });
		expect($$('[data-testid="live-file"]').map((e) => e.textContent?.trim())).toEqual([expect.stringContaining('a.ts'), expect.stringContaining('b.ts')]);
		expect($$('[data-testid="live-step-stat"]').map((e) => e.textContent)).toEqual(['2 lines', '+2 −1']);
	});

	it('puts a screenshot file under the step that took it', () => {
		step('s1', { tool: 'browser_vision', detail: '{}' });
		live.apply(E('file', { task_id: 'k1', file: { id: 'f1', name: 'screenshot.png', mime: 'image/png', size: 5, created_at: 1 } }));
		show({ taskId: 'k1' });
		expect($('[data-testid="live-step"] [data-testid="live-images"] [data-testid="image-thumb"]')).not.toBeNull();
	});

	it('stops the run through the existing stop API, only while it is open', async () => {
		const stop = vi.spyOn(api, 'stopTask').mockResolvedValue(undefined);
		show({ taskId: 'k1' });
		$('[data-testid="live-stop"]')!.click();
		await Promise.resolve();
		expect(stop).toHaveBeenCalledWith('k1');
		live.apply(E('task_update', task({ status: 'done', finished_at: Date.now() })));
		flushSync();
		expect($('[data-testid="live-stop"]')).toBeNull();
		expect($('[data-testid="live-status"]')!.textContent).toContain('Done');
	});

	it('says so when the task is not loaded', () => {
		show({ taskId: 'nope' });
		expect($('[data-testid="live-missing"]')).not.toBeNull();
	});
});

describe('AgentLiveView: a helper', () => {
	const helper = (over: Partial<SubAgent> = {}): SubAgent => ({
		id: 'a1', task_id: 'k1', parent_id: null, kind: 'hermes', name: 'Agent 1', role: 'leaf', goal: 'Crawl the site', status: 'running',
		current_step: '', steps: [], started_at: Date.now() - 3000, ended_at: null, tokens_in: 0, tokens_out: 0, model: 'helper-model', summary: '',
		output: 'Fetching the sitemap now', files: [], pending_approval: null, retry_of: null, attempt: 1, user_spawned: false, can: ['message', 'pause', 'stop'], ...over
	});

	it('follows the helper: its steps, text, model and Stop through the agents store', () => {
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: helper() }));
		agents.apply(E('agent_step', { task_id: 'k1', agent_id: 'a1', step: { step_id: 'x1', title: 'Fetching', state: 'running', tool: 'fetch_url', detail: j({ url: 'https://abc.com/sitemap.xml' }), started_at: Date.now(), elapsed_ms: 0 } }));
		const stop = vi.spyOn(agents, 'stop').mockResolvedValue(true);
		show({ taskId: 'k1', agentId: 'a1' });
		expect($('[data-testid="live-name"]')!.textContent).toBe('Agent 1');
		expect($('[data-testid="live-view"]')!.dataset.kind).toBe('agent');
		expect($('[data-testid="live-model"]')!.textContent).toContain('helper-model');
		expect($('[data-testid="live-now-text"]')!.textContent).toContain('abc.com/sitemap.xml');
		expect($('[data-testid="live-text"]')!.textContent).toContain('Fetching the sitemap now');
		$('[data-testid="live-stop"]')!.click();
		expect(stop).toHaveBeenCalledWith('k1', 'a1');
	});

	it('shows the failure of a helper that failed', () => {
		agents.apply(E('agent_spawned', { task_id: 'k1', agent: helper() }));
		agents.apply(E('agent_finished', { task_id: 'k1', agent_id: 'a1', status: 'failed', error: 'Site unreachable', ended_at: Date.now() }));
		show({ taskId: 'k1', agentId: 'a1' });
		expect($('[data-testid="live-status"]')!.textContent).toContain('Failed');
		expect($('[data-testid="live-error"]')!.textContent).toBe('Site unreachable');
		expect($('[data-testid="live-stop"]')).toBeNull();
	});
});
