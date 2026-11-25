// Approval card (action line, consequence badge, folded command, one-line resolved state) and the
// Files dialog grouping helper files by helper name.
import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import ApprovalCard, { consequenceOf } from '$lib/components/ApprovalCard.svelte';
import FilesPanel from '$lib/components/FilesPanel.svelte';
import { live, type ApprovalRow } from '$lib/state/live.svelte';
import { agents } from '$lib/state/agents.svelte';
import type { FileInfo, SubAgent, Task } from '$lib/api/types';

let comp: ReturnType<typeof mount> | undefined;
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
	live.reset();
	agents.rows = {};
});
const q = (id: string) => document.querySelector(`[data-testid="${id}"]`);

describe('consequenceOf', () => {
	it('names the risk in plain words', () => {
		expect(consequenceOf('rm -rf build')?.label).toBe('Deletes data');
		expect(consequenceOf('sudo apt-get install -y nginx')?.label).toBe('Installs software');
		expect(consequenceOf('systemctl restart nginx')?.label).toBe('Changes the system');
		expect(consequenceOf('curl https://example.com')?.label).toBe('Uses the internet');
		expect(consequenceOf('ls -la')?.label).toBe('Runs a command');
		expect(consequenceOf('', { sideEffect: true })?.label).toBe('Acts for you');
		expect(consequenceOf('')).toBeNull();
	});
});

describe('ApprovalCard', () => {
	const row = (over: Partial<ApprovalRow> = {}): ApprovalRow =>
		({ approval_id: 'a1', summary: 'Restart the web server', command: 'systemctl restart nginx', choices: ['once', 'always', 'deny'], status: 'pending', ...over }) as ApprovalRow;
	const show = (a: ApprovalRow) => {
		comp = mount(ApprovalCard, { target: document.body, props: { taskId: 't1', approval: a } });
		flushSync();
	};

	it('shows action, badge, command and the three choices', () => {
		show(row());
		expect(q('approval-summary')?.textContent).toBe('Restart the web server');
		expect(q('approval-consequence')?.textContent?.trim()).toBe('Changes the system');
		expect(q('approval-command')?.textContent).toBe('systemctl restart nginx');
		expect(q('approval-command-toggle')).toBeNull();
		// ChoiceCard rows (A / B / C): the accessible name says what the choice does
		const buttons = [...document.querySelectorAll<HTMLButtonElement>('[data-testid="approval-choices"] button')];
		expect(buttons.map((b) => b.dataset.value)).toEqual(['once', 'always', 'deny']);
		expect(buttons.map((b) => b.getAttribute('aria-label'))).toEqual([
			'Allow once: Restart the web server',
			'Always allow: Restart the web server',
			'Deny: Restart the web server'
		]);
		expect(buttons[2]!.dataset.tone).toBe('danger');
	});

	it('folds a long command to two lines with a toggle', () => {
		show(row({ command: 'a\nb\nc\nd' }));
		const t = q('approval-command-toggle') as HTMLButtonElement;
		expect(t.getAttribute('aria-expanded')).toBe('false');
		expect(q('approval-command')?.textContent).toBe('a\nb\nc\nd');
		t.click();
		flushSync();
		expect(t.getAttribute('aria-expanded')).toBe('true');
		expect(t.textContent).toContain('Show less');
	});

	it('collapses to one quiet line once settled', () => {
		show(row({ status: 'approved', answer: 'always' }));
		const card = q('approval') as HTMLElement;
		expect(card.dataset.state).toBe('resolved');
		expect(card.textContent).toContain('Always allowed');
		expect(card.querySelector('button')).toBeNull();
		expect(q('approval-command')).toBeNull();
	});

	it('keeps a clarify answer on the resolved line', () => {
		show(row({ kind: 'clarify', command: undefined, status: 'closed', answer: 'my.site' }));
		expect(q('clarify-answer')?.textContent).toBe('my.site');
	});
});

describe('FilesPanel', () => {
	const file = (id: string, name: string): FileInfo => ({ id, name, mime: 'text/plain', size: 10, created_at: 1, thread_id: 'th1', task_id: 't1' });
	const helper = (id: string, name: string, files: SubAgent['files']): SubAgent =>
		({ id, task_id: 't1', parent_id: null, kind: 'hermes', name, role: '', goal: '', status: 'done', current_step: '', steps: [], started_at: 1, ended_at: 2, tokens_in: 0, tokens_out: 0, model: '', summary: '', output: '', files, pending_approval: null, retry_of: null, attempt: 1, user_spawned: false, can: [] }) as SubAgent;

	it('groups helper files under the helper name and keeps chat files apart', () => {
		live.tasks = { t1: { id: 't1', thread_id: 'th1', node_id: 'n1', title: 'x', status: 'done', mode: 'fast', model: 'm', started_at: 1, steps_done: 0 } as Task };
		agents.rows = {
			t1: [
				helper('h1', 'Researcher', [
					{ path: 'seo/audit.md', action: 'written', file_id: 'f2' },
					{ path: 'seo/keywords.csv', action: 'written', file_id: 'f3' },
					{ path: 'notes/read-only.txt', action: 'read' },
					{ path: 'tmp/draft.md', action: 'written' }
				])
			]
		};
		comp = mount(FilesPanel, { target: document.body, props: { open: true, threadId: 'th1', loaded: [file('f1', 'notes.txt'), file('f2', 'audit.md')], onclose: () => {} } });
		flushSync();
		const groups = [...document.querySelectorAll<HTMLElement>('[data-testid="files-group"]')];
		expect(groups.map((g) => g.dataset.group)).toEqual(['chat', 'agent:Researcher']);
		expect(groups[0]!.textContent).toContain('notes.txt');
		expect(groups[0]!.textContent).not.toContain('audit.md');
		const names = [...groups[1]!.querySelectorAll('[data-testid="file-name"]')].map((n) => n.textContent);
		expect(names).toEqual(['audit.md', 'keywords.csv']);
		expect(groups[1]!.textContent).toContain('seo/keywords.csv');
		expect(document.querySelectorAll('[data-testid="file-card"]').length).toBe(3);
	});
});
