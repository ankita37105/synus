// How tool steps (web_search, read_file, terminal, delegate_task, …) read in the step timeline.
// The hub sends `tool` plus a `detail` that is the call's JSON arguments (sometimes cut short at
// 2 KB, so not valid JSON) or plain text, and, once finished, a short `result` preview.
// All of these are handled; raw JSON is never shown, and unknown tools fall back to the step title.
import type { IconName } from '$lib/components/Icon.svelte';

export interface StepLike {
	title: string;
	tool?: string | undefined;
	detail?: string | undefined;
	/** end-of-step preview (docs/autonomy-contract.md: AgentStep.result) */
	result?: string | undefined;
	state: 'running' | 'done' | 'error';
}
export interface StepView {
	icon: IconName;
	/** "Searched", "Wrote", "Started 3 helpers" */
	label: string;
	/** the query, the page, or the file name */
	sub: string;
	/** a safe http(s) link to show when the row is expanded */
	url?: string;
	/** secondary line from the step's result (never raw JSON) */
	note?: string;
}

function args(detail: string | undefined): Record<string, unknown> | null {
	if (!detail) return null;
	try {
		const v: unknown = JSON.parse(detail);
		return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
	} catch {
		return null;
	}
}

const looksJson = (t: string) => /^\s*[{[]/.test(t);

function unescapeJson(s: string): string {
	// drop a dangling escape left by truncation, then decode like JSON would
	const t = s.replace(/\\u[0-9a-fA-F]{0,3}$|\\$/, '');
	try {
		return JSON.parse(`"${t}"`) as string;
	} catch {
		return t.replace(/\\n/g, '\n').replace(/\\t/g, '\t').replace(/\\(["\\/])/g, '$1');
	}
}

/**
 * Arguments from `detail`: strict JSON first; if it was cut short, pull top-level-looking
 * `"key": "value"` / `"key": 12` pairs out with a forgiving regex (an unterminated last string is kept).
 * Also records `_goals` (every "goal" value, for delegate_task batches) and `_urls`.
 */
export function looseArgs(detail: string | undefined): Record<string, unknown> | null {
	const strict = args(detail);
	if (strict || !detail || !looksJson(detail)) return strict;
	const out: Record<string, unknown> = {};
	const goals: string[] = [];
	const re = /"([A-Za-z_][\w-]*)"\s*:\s*(?:"((?:[^"\\]|\\.)*)("?)|(-?\d+(?:\.\d+)?)|(true|false))/g;
	for (let m = re.exec(detail); m; m = re.exec(detail)) {
		const key = m[1]!;
		const val = m[2] !== undefined ? unescapeJson(m[2]) : m[4] !== undefined ? Number(m[4]) : m[5] === 'true';
		if (key === 'goal' && typeof val === 'string') goals.push(val);
		if (!(key in out)) out[key] = val;
	}
	const urls = detail.match(/https?:\/\/[^"\s\\,\]}]+/g);
	if (goals.length) out._goals = goals;
	if (urls) out._urls = urls;
	return Object.keys(out).length ? out : null;
}

const str = (v: unknown) => (typeof v === 'string' ? v : '');
const firstLine = (t: string | undefined) => (t ?? '').split('\n', 1)[0]!.trim();
/** plain-text detail (not JSON) as a fallback value; JSON-looking text is never shown */
const plain = (t: string | undefined) => (t && !looksJson(t) ? firstLine(t) : '');
const baseName = (p: string) => p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ?? p;

export function safeUrl(raw: string): string | null {
	try {
		const u = new URL(raw);
		return u.protocol === 'http:' || u.protocol === 'https:' ? u.toString() : null;
	} catch {
		return null;
	}
}

/** Short, readable form of a URL: host and path. */
export function shortUrl(raw: string): string {
	try {
		const u = new URL(raw);
		const path = u.pathname === '/' ? '' : u.pathname;
		return `${u.host}${path}`.slice(0, 80);
	} catch {
		return raw.slice(0, 80);
	}
}

/** Connector tools (docs/SYNUS-API.md, Connectors v3.2). `sideEffect` ones ask for approval. */
export interface ConnectorToolInfo {
	connector: string;
	icon: IconName;
	/** present / past tense for the timeline */
	doing: string;
	done: string;
	/** what the approval card says the agent wants to do */
	action: string;
	sideEffect: boolean;
}
const CONNECTOR_TOOLS: Record<string, ConnectorToolInfo> = {
	gmail_search: { connector: 'Gmail', icon: 'mail', doing: 'Searching Gmail', done: 'Searched Gmail', action: 'Search your email', sideEffect: false },
	gmail_read: { connector: 'Gmail', icon: 'mail', doing: 'Reading an email', done: 'Read an email', action: 'Read an email', sideEffect: false },
	gmail_draft: { connector: 'Gmail', icon: 'mail', doing: 'Drafting an email', done: 'Drafted an email', action: 'Save an email draft', sideEffect: false },
	gmail_send: { connector: 'Gmail', icon: 'mail', doing: 'Sending an email', done: 'Sent an email', action: 'Send an email', sideEffect: true },
	calendar_list: { connector: 'Calendar', icon: 'calendar', doing: 'Checking your calendar', done: 'Checked your calendar', action: 'Read your calendar', sideEffect: false },
	calendar_create_event: { connector: 'Calendar', icon: 'calendar', doing: 'Creating an event', done: 'Created an event', action: 'Create a calendar event', sideEffect: true },
	calendar_update_event: { connector: 'Calendar', icon: 'calendar', doing: 'Updating an event', done: 'Updated an event', action: 'Change a calendar event', sideEffect: true },
	drive_search: { connector: 'Drive', icon: 'folder', doing: 'Searching Drive', done: 'Searched Drive', action: 'Search your Drive', sideEffect: false },
	drive_read: { connector: 'Drive', icon: 'file', doing: 'Reading a Drive file', done: 'Read a Drive file', action: 'Read a Drive file', sideEffect: false },
	drive_upload: { connector: 'Drive', icon: 'file', doing: 'Uploading to Drive', done: 'Uploaded to Drive', action: 'Upload a file to Drive', sideEffect: true },
	github_search: { connector: 'GitHub', icon: 'search', doing: 'Searching GitHub', done: 'Searched GitHub', action: 'Search GitHub', sideEffect: false },
	github_read: { connector: 'GitHub', icon: 'file', doing: 'Reading from GitHub', done: 'Read from GitHub', action: 'Read from GitHub', sideEffect: false },
	github_create_issue: { connector: 'GitHub', icon: 'file', doing: 'Opening an issue', done: 'Opened an issue', action: 'Open a GitHub issue', sideEffect: true },
	github_comment: { connector: 'GitHub', icon: 'chat', doing: 'Commenting on GitHub', done: 'Commented on GitHub', action: 'Post a GitHub comment', sideEffect: true }
};

/** Info for a built-in connector tool, or for a remote MCP tool named `<label>__<tool>`. */
export function connectorToolInfo(tool: string | undefined): ConnectorToolInfo | null {
	if (!tool) return null;
	const known = CONNECTOR_TOOLS[tool];
	if (known) return known;
	const i = tool.indexOf('__');
	if (i > 0 && i < tool.length - 2) {
		const label = tool.slice(0, i);
		const name = tool.slice(i + 2).replace(/[_-]+/g, ' ');
		return { connector: label, icon: 'plug', doing: `${label}: ${name}`, done: `${label}: ${name}`, action: `${name} (${label})`, sideEffect: false };
	}
	return null;
}

const clip = (t: string, n = 70) => (t.length > n ? `${t.slice(0, n - 1)}…` : t);
const pick = (a: Record<string, unknown> | null, ...keys: string[]) => {
	for (const k of keys) {
		const v = a?.[k];
		if (typeof v === 'string' && v.trim()) return v.trim();
		if (typeof v === 'number') return String(v);
		if (Array.isArray(v) && v.length && v.every((x) => typeof x === 'string')) return (v as string[]).join(', ');
	}
	return '';
};

/** The short "what" of a connector call: recipient and subject, query, event title. */
export function connectorSub(tool: string, a: Record<string, unknown> | null): string {
	switch (tool) {
		case 'gmail_send':
		case 'gmail_draft': {
			const to = pick(a, 'to');
			const subject = pick(a, 'subject');
			return clip([to && `to ${to}`, subject && `“${subject}”`].filter(Boolean).join(' '));
		}
		case 'calendar_create_event':
		case 'calendar_update_event':
			return clip(pick(a, 'title', 'summary'));
		case 'calendar_list':
			return clip(pick(a, 'range', 'from', 'date'));
		case 'drive_upload':
			return clip(pick(a, 'name', 'filename'));
		case 'github_create_issue':
			return clip([pick(a, 'repo'), pick(a, 'title')].filter(Boolean).join(': '));
		case 'github_comment':
			return clip([pick(a, 'repo'), pick(a, 'issue', 'number') && `#${pick(a, 'issue', 'number')}`].filter(Boolean).join(' '));
		default:
			return clip(pick(a, 'query', 'subject', 'title', 'name', 'id', 'repo'));
	}
}

/** Labelled lines for an approval card (what exactly will happen). Long text is clipped. */
export function approvalRows(tool: string, a: Record<string, unknown> | null): { label: string; value: string }[] {
	if (!a) return [];
	const rows: { label: string; value: string }[] = [];
	const add = (label: string, ...keys: string[]) => {
		const v = pick(a, ...keys);
		if (v) rows.push({ label, value: v });
	};
	switch (tool) {
		case 'gmail_send':
			add('To', 'to');
			add('Cc', 'cc');
			add('Subject', 'subject');
			add('Message', 'body');
			break;
		case 'calendar_create_event':
		case 'calendar_update_event':
			add('Event', 'title', 'summary');
			add('When', 'start', 'when');
			add('Until', 'end');
			add('Guests', 'attendees');
			break;
		case 'drive_upload':
			add('File', 'name', 'filename');
			add('Folder', 'folder');
			break;
		case 'github_create_issue':
			add('Repository', 'repo');
			add('Title', 'title');
			add('Details', 'body');
			break;
		case 'github_comment':
			add('Repository', 'repo');
			add('On', 'issue', 'number');
			add('Comment', 'body');
			break;
		default:
			for (const [k, v] of Object.entries(a).slice(0, 4))
				if (typeof v === 'string' && v) rows.push({ label: k, value: v });
	}
	return rows;
}

export function parseArgs(detail: string | undefined) {
	return args(detail);
}

/** A short secondary line from the step result: an error/summary field of JSON, else its first line. */
export function resultNote(result: string | undefined): string {
	if (!result || !result.trim()) return '';
	if (looksJson(result)) {
		const r = looseArgs(result);
		const v = pick(r, 'error', 'message', 'summary', 'status', 'output');
		return v && !looksJson(v) ? clip(firstLine(v), 120) : '';
	}
	return clip(firstLine(result), 120);
}

/** Path a patch touches: `path`, or the first "*** Update File: x" line of a V4A patch. */
function patchPath(a: Record<string, unknown> | null, detail: string | undefined): string {
	const p = pick(a, 'path', 'file_path', 'filename');
	if (p) return p;
	const m = /\*\*\* (?:Update|Add|Delete) File:\s*([^\n\\"]+)/.exec(str(a?.patch) || detail || '');
	return m ? m[1]!.trim() : '';
}

/** "npm test --silent" from "cd /app && npm test --silent -- --reporter dot". */
function commandWords(cmd: string): string {
	const line = firstLine(cmd);
	const parts = line.split(/\s*(?:&&|;)\s*/).filter((p) => p && !/^cd\s/.test(p));
	const main = (parts[0] ?? line).trim();
	return clip(main.split(/\s+/).slice(0, 4).join(' '), 60);
}

function helperGoals(a: Record<string, unknown> | null): string[] {
	if (!a) return [];
	if (Array.isArray(a.tasks)) {
		const g = a.tasks.map((t) => (t && typeof t === 'object' ? str((t as Record<string, unknown>).goal) : str(t))).filter(Boolean);
		if (g.length || a.tasks.length) return g.length ? g : a.tasks.map(() => '');
	}
	if (Array.isArray(a._goals) && a._goals.length) return a._goals as string[];
	const g = pick(a, 'goal');
	return g ? [g] : [];
}

/** host of a url (or the text itself when it is not one) for the vault steps */
function vaultHost(raw: string): string {
	if (!raw) return '';
	try {
		return new URL(raw.includes('://') ? raw : `https://${raw}`).host;
	} catch {
		return clip(raw, 60);
	}
}

const n = (k: number, one: string, many = `${one}s`) => `${k} ${k === 1 ? one : many}`;

function toolView(tool: string, running: boolean, a: Record<string, unknown> | null, detail: string | undefined): StepView | null {
	const t = (doing: string, done: string) => (running ? doing : done);
	switch (tool) {
		case 'web_search':
			return { icon: 'search', label: t('Searching', 'Searched'), sub: clip(pick(a, 'query', 'q') || plain(detail), 90) };
		case 'fetch_url':
		case 'web_extract':
		case 'web_fetch': {
			const list = Array.isArray(a?.urls) ? (a.urls as unknown[]).map(str).filter(Boolean) : Array.isArray(a?._urls) ? (a._urls as string[]) : [];
			const raw = pick(a, 'url') || list[0] || plain(detail);
			const url = raw ? safeUrl(raw) : null;
			const many = list.length > 1;
			return {
				icon: 'globe',
				label: many ? t(`Reading ${list.length} pages`, `Read ${list.length} pages`) : t('Reading', 'Read'),
				sub: raw ? shortUrl(raw) : '',
				...(url ? { url } : {})
			};
		}
		case 'write_file':
		case 'create_file':
		case 'patch':
		case 'edit_file': {
			const p = tool === 'patch' || tool === 'edit_file' ? patchPath(a, detail) : pick(a, 'path', 'filename', 'file_path') || plain(detail);
			return { icon: 'file', label: t(tool === 'patch' || tool === 'edit_file' ? 'Editing' : 'Writing', 'Wrote'), sub: p ? baseName(p) : '' };
		}
		case 'read_file': {
			const p = pick(a, 'path', 'file_path', 'filename') || plain(detail);
			return { icon: 'file', label: t('Opening', 'Opened'), sub: p ? baseName(p) : '' };
		}
		case 'search_files':
			return { icon: 'search', label: t('Searching files', 'Searched files'), sub: clip(pick(a, 'pattern', 'query') || plain(detail)) };
		case 'terminal':
		case 'shell':
		case 'bash': {
			const c = pick(a, 'command', 'cmd') || plain(detail).replace(/^\$\s*/, '');
			return { icon: 'terminal', label: t('Running', 'Ran'), sub: c ? commandWords(c) : '' };
		}
		case 'execute_code':
			return { icon: 'code', label: t('Running code', 'Ran code'), sub: '' };
		case 'delegate_task': {
			const goals = helperGoals(a);
			if (goals.length > 1) return { icon: 'users', label: t(`Starting ${goals.length} helpers`, `Started ${goals.length} helpers`), sub: clip(goals[0] ?? '') };
			return { icon: 'users', label: t('Starting a helper', 'Started a helper'), sub: clip(goals[0] || plain(detail)) };
		}
		case 'cronjob':
		case 'cronjob_manage':
		case 'schedule_cronjob': {
			const action = pick(a, 'action').toLowerCase();
			const name = clip(pick(a, 'name', 'job_name', 'schedule', 'job_id') || plain(detail));
			if (action === 'list') return { icon: 'clock', label: t('Checking schedules', 'Checked schedules'), sub: '' };
			if (action === 'remove' || action === 'delete') return { icon: 'clock', label: t('Removing schedule', 'Removed schedule'), sub: name };
			if (action === 'pause') return { icon: 'clock', label: t('Pausing schedule', 'Paused schedule'), sub: name };
			if (action === 'resume') return { icon: 'clock', label: t('Resuming schedule', 'Resumed schedule'), sub: name };
			if (action === 'run') return { icon: 'clock', label: t('Running schedule', 'Ran schedule'), sub: name };
			if (action === 'update' || action === 'edit') return { icon: 'clock', label: t('Updating schedule', 'Updated schedule'), sub: name };
			return { icon: 'clock', label: t('Scheduling', 'Scheduled'), sub: name };
		}
		case 'browser_navigate': {
			const raw = pick(a, 'url') || plain(detail);
			const url = raw ? safeUrl(raw) : null;
			return { icon: 'monitor', label: t('Opening', 'Opened'), sub: raw ? shortUrl(raw) : '', ...(url ? { url } : {}) };
		}
		case 'browser_click':
			return { icon: 'monitor', label: t('Clicking', 'Clicked'), sub: clip(pick(a, 'element', 'text', 'ref', 'selector')) };
		case 'browser_type':
			return { icon: 'monitor', label: t('Typing', 'Typed'), sub: clip(pick(a, 'text'), 50) };
		case 'browser_press':
			return { icon: 'monitor', label: t('Pressing', 'Pressed'), sub: pick(a, 'key') };
		case 'browser_scroll':
			return { icon: 'monitor', label: t('Scrolling', 'Scrolled'), sub: pick(a, 'direction') };
		case 'browser_back':
			return { icon: 'monitor', label: t('Going back', 'Went back'), sub: '' };
		case 'browser_snapshot':
		case 'browser_vision':
		case 'browser_get_images':
			return { icon: 'eye', label: t('Looking at the page', 'Looked at the page'), sub: '' };
		case 'browser_console':
			return { icon: 'monitor', label: t('Checking the page console', 'Checked the page console'), sub: '' };
		case 'vision_analyze':
			return { icon: 'eye', label: t('Looking at an image', 'Looked at an image'), sub: '' };
		case 'browser_vault': {
			// Never reads `password`: only action, url/host, username, label.
			const action = pick(a, 'action');
			const host = vaultHost(pick(a, 'url', 'host', 'site'));
			const user = pick(a, 'username', 'user', 'email');
			const hostUser = [host, user].filter(Boolean).join(' · ');
			switch (action) {
				case 'create_login':
					return { icon: 'key', label: t('Creating account', 'Created account'), sub: hostUser };
				case 'fill_new_password':
					return { icon: 'key', label: t('Filling password', 'Filled password'), sub: '' };
				case 'save_login':
					return { icon: 'key', label: t('Saving login', 'Saved login to vault'), sub: hostUser };
				case 'login':
					return { icon: 'key', label: t('Logging in', 'Logged in'), sub: pick(a, 'label') || host };
				case 'request_login':
					return { icon: 'lock', label: t('Asking for a login', 'Asked for a login'), sub: pick(a, 'label') || host };
				case 'list':
					return { icon: 'lock', label: t('Checking saved logins', 'Checked saved logins'), sub: '' };
				case 'fill':
					return { icon: 'key', label: t('Filling in a login', 'Filled in a login'), sub: pick(a, 'label') || host };
				case 'enter_code':
					return { icon: 'key', label: t('Entering a code', 'Entered a code'), sub: '' };
				case 'unlock':
					return { icon: 'lock', label: t('Unlocking the vault', 'Unlocked the vault'), sub: '' };
				default:
					return { icon: 'lock', label: t('Using saved logins', 'Used saved logins'), sub: '' };
			}
		}
		case 'image_generate':
			return { icon: 'image', label: t('Making an image', 'Made an image'), sub: clip(pick(a, 'prompt'), 60) };
		default:
			if (tool.startsWith('browser_')) {
				const what = tool.slice(8).replace(/_/g, ' ');
				return { icon: 'monitor', label: `Browser: ${what}`, sub: '' };
			}
			return null;
	}
}

export function stepView(s: StepLike): StepView | null {
	const running = s.state === 'running';
	const a = looseArgs(s.detail);
	const ct = connectorToolInfo(s.tool);
	let v: StepView | null = null;
	if (ct && s.tool) {
		v = { icon: ct.icon, label: running ? ct.doing : ct.done, sub: s.tool.includes('__') ? '' : connectorSub(s.tool, a) };
	} else if (s.tool) {
		v = toolView(s.tool, running, a, s.detail);
	}
	if (!v) return null;
	if (looksJson(v.sub)) v.sub = '';
	const note = running ? '' : resultNote(s.result);
	if (note) v.note = note;
	return v;
}

/** What one step counts as in the findings summary (null: not counted). */
function tallyKey(s: StepLike, a: Record<string, unknown> | null): [string, number] | null {
	const tool = s.tool ?? '';
	if (connectorToolInfo(tool)) return ['app', 1];
	switch (tool) {
		case 'web_search':
		case 'search_files':
			return ['search', 1];
		case 'fetch_url':
		case 'web_fetch':
		case 'browser_navigate':
			return ['page', 1];
		case 'web_extract': {
			const list = Array.isArray(a?.urls) ? a.urls.length : Array.isArray(a?._urls) ? (a._urls as unknown[]).length : 0;
			return ['page', Math.max(1, list)];
		}
		case 'write_file':
		case 'create_file':
		case 'patch':
		case 'edit_file':
			return ['written', 1];
		case 'read_file':
			return ['opened', 1];
		case 'terminal':
		case 'shell':
		case 'bash':
		case 'execute_code':
			return ['command', 1];
		case 'delegate_task':
			return ['helper', Math.max(1, helperGoals(a).length)];
		case 'cronjob':
		case 'cronjob_manage':
		case 'schedule_cronjob': {
			const action = pick(a, 'action').toLowerCase();
			return !action || action === 'create' || action === 'add' ? ['schedule', 1] : null;
		}
		default:
			return null;
	}
}

const TALLY: [key: string, one: string, many: string][] = [
	['search', 'search', 'searches'],
	['page', 'page read', 'pages read'],
	['written', 'file written', 'files written'],
	['opened', 'file opened', 'files opened'],
	['command', 'command run', 'commands run'],
	['helper', 'helper', 'helpers'],
	['schedule', 'schedule set', 'schedules set'],
	['app', 'app action', 'app actions']
];

/** Short phrases for a findings card, e.g. ["12 searches", "3 pages read", "2 files written"]. */
export function stepTally(steps: readonly StepLike[]): string[] {
	const counts = new Map<string, number>();
	for (const s of steps) {
		if (s.state === 'error') continue;
		const k = tallyKey(s, looseArgs(s.detail));
		if (k) counts.set(k[0], (counts.get(k[0]) ?? 0) + k[1]);
	}
	return TALLY.filter(([k]) => counts.get(k)).map(([k, one, many]) => n(counts.get(k)!, one, many));
}

/** "12 searches · 3 pages read · 2 files written" (empty when nothing countable happened). */
export function summarizeSteps(steps: readonly StepLike[]): string {
	return stepTally(steps).join(' · ');
}
