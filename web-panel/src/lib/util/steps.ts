// How tool steps (web_search, fetch_url, create_file) read in the step timeline.
// The hub sends `tool` plus a `detail` that is either the call's JSON arguments or plain text;
// both are handled and anything unexpected falls back to the step's own title.
import type { IconName } from '$lib/components/Icon.svelte';

export interface StepLike {
	title: string;
	tool?: string | undefined;
	detail?: string | undefined;
	state: 'running' | 'done' | 'error';
}
export interface StepView {
	icon: IconName;
	/** "Searched the web" */
	label: string;
	/** the query, the page, or the file name */
	sub: string;
	/** a safe http(s) link to show when the row is expanded */
	url?: string;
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
const str = (v: unknown) => (typeof v === 'string' ? v : '');
const firstLine = (t: string | undefined) => (t ?? '').split('\n', 1)[0]!.trim();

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

export function stepView(s: StepLike): StepView | null {
	const running = s.state === 'running';
	const a = args(s.detail);
	const ct = connectorToolInfo(s.tool);
	if (ct && s.tool) {
		return {
			icon: ct.icon,
			label: running ? ct.doing : ct.done,
			sub: s.tool.includes('__') ? '' : connectorSub(s.tool, a)
		};
	}
	switch (s.tool) {
		case 'web_search': {
			const q = str(a?.query) || (a ? '' : firstLine(s.detail));
			return { icon: 'search', label: running ? 'Searching the web' : 'Searched the web', sub: q };
		}
		case 'fetch_url': {
			const raw = str(a?.url) || (a ? '' : firstLine(s.detail));
			const url = safeUrl(raw);
			return { icon: 'globe', label: running ? 'Reading' : 'Read', sub: raw ? shortUrl(raw) : '', ...(url ? { url } : {}) };
		}
		case 'create_file': {
			const name = str(a?.filename) || (a ? '' : firstLine(s.detail));
			return { icon: 'file', label: running ? 'Creating file' : 'Created file', sub: name };
		}
		default:
			return null;
	}
}
