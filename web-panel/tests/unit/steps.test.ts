import { describe, it, expect } from 'vitest';
import { looseArgs, resultNote, stepTally, stepView, summarizeSteps, type StepLike } from '$lib/util/steps';

const done = (tool: string, args: unknown, extra: Partial<StepLike> = {}): StepLike => ({
	title: 'step',
	tool,
	state: 'done',
	detail: typeof args === 'string' ? args : JSON.stringify(args),
	...extra
});

describe('stepView labels', () => {
	it('search, pages, files', () => {
		expect(stepView(done('web_search', { query: 'best vps 2026' }))).toMatchObject({ label: 'Searched', sub: 'best vps 2026' });
		expect(stepView(done('web_extract', { urls: ['https://a.com/x', 'https://b.com/y'] }))).toMatchObject({
			icon: 'globe',
			label: 'Read 2 pages',
			sub: 'a.com/x',
			url: 'https://a.com/x'
		});
		expect(stepView(done('web_extract', { urls: ['https://a.com/docs/'] }))).toMatchObject({ label: 'Read', sub: 'a.com/docs/' });
		expect(stepView(done('write_file', { path: '/home/u/out/report.md', content: 'x' }))).toMatchObject({ label: 'Wrote', sub: 'report.md' });
		expect(stepView(done('patch', { mode: 'replace', path: 'C:\\w\\app.py', old_string: 'a', new_string: 'b' }))).toMatchObject({
			label: 'Wrote',
			sub: 'app.py'
		});
		expect(stepView(done('patch', { mode: 'patch', patch: '*** Begin Patch\n*** Update File: src/main.go\n@@' }))).toMatchObject({ sub: 'main.go' });
		expect(stepView(done('read_file', { path: '/srv/notes/todo.txt' }))).toMatchObject({ label: 'Opened', sub: 'todo.txt' });
		expect(stepView({ ...done('write_file', { path: 'a/b.txt' }), state: 'running' })).toMatchObject({ label: 'Writing' });
	});

	it('terminal shows the first command words', () => {
		expect(stepView(done('terminal', { command: 'cd /app && npm test --silent -- --reporter dot' }))).toMatchObject({
			icon: 'terminal',
			label: 'Ran',
			sub: 'npm test --silent --'
		});
		expect(stepView(done('terminal', '$ ls -la'))).toMatchObject({ label: 'Ran', sub: 'ls -la' });
	});

	it('delegate_task: one goal or N helpers', () => {
		expect(stepView(done('delegate_task', { goal: 'Find 20 leads' }))).toMatchObject({ label: 'Started a helper', sub: 'Find 20 leads' });
		const many = stepView(done('delegate_task', { tasks: [{ goal: 'A' }, { goal: 'B' }, { goal: 'C' }] }));
		expect(many).toMatchObject({ icon: 'users', label: 'Started 3 helpers', sub: 'A' });
		expect(stepView({ ...done('delegate_task', { tasks: [{ goal: 'A' }, { goal: 'B' }] }), state: 'running' })?.label).toBe('Starting 2 helpers');
	});

	it('cronjob: scheduled name, other actions', () => {
		expect(stepView(done('cronjob', { action: 'create', name: 'Daily digest', schedule: '0 9 * * *' }))).toMatchObject({
			icon: 'clock',
			label: 'Scheduled',
			sub: 'Daily digest'
		});
		expect(stepView(done('cronjob_manage', { action: 'list' }))).toMatchObject({ label: 'Checked schedules', sub: '' });
		expect(stepView(done('cronjob_manage', { action: 'remove', job_id: 'j1' }))).toMatchObject({ label: 'Removed schedule', sub: 'j1' });
	});

	it('browser tools', () => {
		expect(stepView(done('browser_navigate', { url: 'https://shop.example.com/cart' }))).toMatchObject({
			label: 'Opened',
			sub: 'shop.example.com/cart',
			url: 'https://shop.example.com/cart'
		});
		expect(stepView(done('browser_click', { ref: '@e5' }))).toMatchObject({ label: 'Clicked', sub: '@e5' });
		expect(stepView(done('browser_type', { ref: '@e2', text: 'hello' }))).toMatchObject({ label: 'Typed', sub: 'hello' });
		expect(stepView(done('browser_snapshot', {}))).toMatchObject({ label: 'Looked at the page' });
		expect(stepView(done('browser_wobble', {}))).toMatchObject({ label: 'Browser: wobble' });
	});

	it('connector tools still read as before', () => {
		expect(stepView(done('gmail_send', { to: 'a@b.co', subject: 'Hi' }))).toMatchObject({ label: 'Sent an email', sub: 'to a@b.co “Hi”' });
		expect(stepView(done('notion__create_page', {}))).toMatchObject({ icon: 'plug', sub: '' });
	});
});

describe('truncated or odd detail', () => {
	it('pulls fields out of cut-off JSON', () => {
		const cut = '{"path": "/home/u/big/report.md", "content": "# Report\\n\\nLots of text that was cut';
		expect(stepView(done('write_file', cut))).toMatchObject({ label: 'Wrote', sub: 'report.md' });
		const q = '{"query": "how to set up a \\"vps\\" fast", "max_res';
		expect(stepView(done('web_search', q))).toMatchObject({ sub: 'how to set up a "vps" fast' });
		const cutCmd = '{"command": "cd /srv && python manage.py migrate --noinput && echo do';
		expect(stepView(done('terminal', cutCmd))?.sub).toBe('python manage.py migrate --noinput');
		const tasks = '{"tasks": [{"goal": "Research A", "toolsets": ["web"]}, {"goal": "Research B"}, {"goal": "Rese';
		expect(stepView(done('delegate_task', tasks))).toMatchObject({ label: 'Started 3 helpers', sub: 'Research A' });
		const urls = '{"urls": ["https://a.com/1", "https://b.com/2", "https://c.co';
		expect(stepView(done('web_extract', urls))?.label).toBe('Read 3 pages');
	});

	it('never shows a lone brace or raw JSON', () => {
		for (const tool of ['web_search', 'write_file', 'read_file', 'terminal', 'delegate_task', 'cronjob', 'fetch_url', 'browser_navigate']) {
			for (const detail of ['{', '{"', '[1,2', '{"unrelated": 1', '{}']) {
				const v = stepView(done(tool, detail));
				expect(v, `${tool} ${detail}`).not.toBeNull();
				expect(v!.sub.startsWith('{') || v!.sub.startsWith('['), `${tool} ${detail}`).toBe(false);
				expect(v!.label).not.toMatch(/[{}]/);
			}
		}
	});

	it('looseArgs keeps strict parse when valid', () => {
		expect(looseArgs('{"a":[1,2]}')).toEqual({ a: [1, 2] });
		expect(looseArgs('not json')).toBeNull();
		expect(looseArgs('{"n": 3, "ok": true, "s": "x')).toMatchObject({ n: 3, ok: true, s: 'x' });
	});
});

describe('result as secondary text', () => {
	it('uses the first line, or an error/summary field of JSON', () => {
		expect(stepView(done('terminal', { command: 'ls' }, { result: 'a.txt\nb.txt' }))?.note).toBe('a.txt');
		expect(resultNote('{"error": "File not found"}')).toBe('File not found');
		expect(resultNote('{"output": {"x": 1}}')).toBe('');
		expect(resultNote('{"bytes_written": 12')).toBe('');
		expect(stepView({ ...done('terminal', { command: 'ls' }, { result: 'x' }), state: 'running' })?.note).toBeUndefined();
	});
});

describe('summarizeSteps', () => {
	it('counts searches, pages, files and helpers', () => {
		const steps: StepLike[] = [
			...Array.from({ length: 12 }, (_, i) => done('web_search', { query: `q${i}` })),
			done('web_extract', { urls: ['https://a.com', 'https://b.com'] }),
			done('fetch_url', { url: 'https://c.com' }),
			done('write_file', { path: 'a.md' }),
			done('patch', { path: 'b.md' }),
			done('read_file', { path: 'c.md' }),
			done('delegate_task', { tasks: [{ goal: 'x' }, { goal: 'y' }] }),
			done('web_search', { query: 'failed' }, { state: 'error' }),
			done('todo', {})
		];
		expect(summarizeSteps(steps)).toBe('12 searches · 3 pages read · 2 files written · 1 file opened · 2 helpers');
		expect(stepTally([done('terminal', { command: 'ls' }), done('cronjob', { action: 'create', name: 'x' })])).toEqual([
			'1 command run',
			'1 schedule set'
		]);
		expect(summarizeSteps([])).toBe('');
	});
});

describe('browser_vault steps', () => {
	const v = (args: Record<string, unknown>, state: StepLike['state'] = 'done', result?: string) =>
		stepView({ title: 'x', tool: 'browser_vault', detail: JSON.stringify(args), state, ...(result ? { result } : {}) });

	it('labels create_login and fill_new_password', () => {
		const a = { action: 'create_login', username: 'me@x.com', url: 'https://www.site.com/signup', purpose: 'p' };
		expect(v(a)).toMatchObject({ label: 'Created account', sub: 'www.site.com · me@x.com' });
		expect(v(a, 'running')?.label).toBe('Creating account');
		expect(v({ action: 'create_login', username: 'me@x.com' })?.sub).toBe('me@x.com');
		expect(v({ action: 'fill_new_password', handle: 'h1' }, 'running')?.label).toBe('Filling password');
		expect(v({ action: 'fill_new_password', handle: 'h1' })?.label).toBe('Filled password');
	});

	it('labels the other actions', () => {
		expect(v({ action: 'login', label: 'Work' })).toMatchObject({ label: 'Logged in', sub: 'Work' });
		expect(v({ action: 'request_login', url: 'https://a.com' }, 'running')).toMatchObject({ label: 'Asking for a login', sub: 'a.com' });
		expect(v({ action: 'request_login' })?.label).toBe('Asked for a login');
		expect(v({ action: 'list' })?.label).toBe('Checked saved logins');
		expect(v({ action: 'save_login', url: 'https://a.com', username: 'u' })).toMatchObject({ label: 'Saved login to vault', sub: 'a.com · u' });
	});

	it('never renders a password', () => {
		const secret = 'hunter2-SECRET';
		for (const state of ['running', 'done', 'error'] as const) {
			const view = v({ action: 'save_login', url: 'https://a.com', username: 'u', password: secret }, state);
			expect(JSON.stringify(view)).not.toContain(secret);
		}
		// truncated (non-JSON) args
		const cut = stepView({ title: 'x', tool: 'browser_vault', detail: `{"action":"save_login","username":"u","password":"${secret}`, state: 'done' });
		expect(JSON.stringify(cut)).not.toContain(secret);
	});
});
