import { describe, it, expect } from 'vitest';
import type { CatalogEntry } from '$lib/api/types';
import {
	categoriesOf,
	filterCatalog,
	kindLabel,
	monogram,
	needsDialog,
	oauthErrorMessage,
	placeholderLabel,
	safeAuthUrl,
	safeIconUrl,
	scopeLabel,
	toolCount,
	urlPlaceholders,
	validateMcpUrl,
	validatePlaceholder
} from '$lib/util/connectors';
import { approvalRows, connectorToolInfo, stepView } from '$lib/util/steps';

const e = (id: string, extra: Partial<CatalogEntry> = {}): CatalogEntry => ({
	id,
	name: id,
	category: 'Developer',
	description: `${id} description`,
	kind: 'remote_oauth',
	docs_url: 'https://example.com',
	maintainer: 'x',
	...extra
});

const catalog: CatalogEntry[] = [
	e('atlassian-rovo', { name: 'Atlassian', aliases: ['jira', 'confluence'], category: 'Project Management' }),
	e('exa', { name: 'Exa Search', kind: 'remote_key', category: 'Data & Search', description: 'Web search for agents' }),
	e('grafana', { name: 'Grafana', kind: 'node_local', category: 'Cloud & Infra', env: ['GRAFANA_URL'] }),
	e('freshdesk', { name: 'Freshdesk', kind: 'remote_key', mcp_url: 'https://<subdomain>.freshdesk.com/mcp', url_template: true })
];

describe('catalog search', () => {
	it('matches name, description, category and id', () => {
		expect(filterCatalog(catalog, 'exa', '').map((c) => c.id)).toEqual(['exa']);
		expect(filterCatalog(catalog, 'web search', '').map((c) => c.id)).toEqual(['exa']);
		expect(filterCatalog(catalog, 'infra', '').map((c) => c.id)).toEqual(['grafana']);
	});
	it('matches aliases (jira finds the Atlassian server)', () => {
		expect(filterCatalog(catalog, 'JIRA', '').map((c) => c.id)).toEqual(['atlassian-rovo']);
	});
	it('filters by category and combines with the query', () => {
		expect(filterCatalog(catalog, '', 'Data & Search')).toHaveLength(1);
		expect(filterCatalog(catalog, 'exa', 'Developer')).toHaveLength(0);
		expect(filterCatalog(catalog, '  ', '')).toHaveLength(4);
	});
	it('lists categories once, sorted', () => {
		expect(categoriesOf(catalog)).toEqual(['Cloud & Infra', 'Data & Search', 'Developer', 'Project Management']);
	});
});

describe('labels and icons', () => {
	it('names the connect style', () => {
		expect(kindLabel('remote_oauth')).toBe('Sign in');
		expect(kindLabel('remote_key')).toBe('API key');
		expect(kindLabel('node_local')).toBe('Runs on your server');
	});
	it('makes a monogram', () => {
		expect(monogram('Notion')).toBe('NO');
		expect(monogram('Google Cloud (Compute)')).toBe('GC');
		expect(monogram('')).toBe('?');
	});
	it('only renders https icons', () => {
		expect(safeIconUrl('https://cdn.example.com/a.svg')).toBe('https://cdn.example.com/a.svg');
		expect(safeIconUrl('http://cdn.example.com/a.svg')).toBeNull();
		expect(safeIconUrl('javascript:alert(1)')).toBeNull();
		expect(safeIconUrl(undefined)).toBeNull();
	});
	it('counts tools from either field', () => {
		const base = { id: '1', type: 'mcp', label: 'x', status: 'connected' as const, scopes: [], created_at: 0 };
		expect(toolCount({ ...base, tool_count: 4 })).toBe(4);
		expect(toolCount({ ...base, tools: ['a', 'b'] })).toBe(2);
		expect(toolCount(base)).toBeNull();
	});
	it('prettifies scopes', () => {
		expect(scopeLabel('gmail.send')).toBe('gmail send');
		expect(scopeLabel('https://www.googleapis.com/auth/calendar.events')).toBe('calendar events');
	});
});

describe('safe redirects and URLs', () => {
	it('OAuth redirects go to https or a local path only', () => {
		expect(safeAuthUrl('https://accounts.google.com/o/oauth2/auth?x=1')).toContain('accounts.google.com');
		expect(safeAuthUrl('/settings/connectors?connected=google')).toBe('/settings/connectors?connected=google');
		expect(safeAuthUrl('//evil.example.com')).toBeNull();
		expect(safeAuthUrl('http://accounts.example.com')).toBeNull();
		expect(safeAuthUrl('javascript:alert(1)')).toBeNull();
	});
	it('custom MCP servers need an https URL without credentials', () => {
		expect(validateMcpUrl('https://mcp.example.com/mcp')).toBeNull();
		expect(validateMcpUrl('')).toMatch(/Enter/);
		expect(validateMcpUrl('mcp.example.com')).toMatch(/URL/);
		expect(validateMcpUrl('http://mcp.example.com')).toMatch(/https/);
		expect(validateMcpUrl('https://user:pw@mcp.example.com')).toMatch(/key field/);
	});
	it('explains OAuth errors', () => {
		expect(oauthErrorMessage('access_denied')).toMatch(/cancelled/);
		expect(oauthErrorMessage('session_mismatch')).toMatch(/same browser/);
		expect(oauthErrorMessage('issuer_mismatch')).toMatch(/refused for safety/);
		expect(oauthErrorMessage('something_else')).toMatch(/try again/i);
	});
});

describe('url templates', () => {
	it('finds <angle> and {curly} placeholders, once each, in order', () => {
		expect(
			urlPlaceholders(e('t', { url_template: true, mcp_url: 'https://<account_url>/api/v2/databases/{database}/schemas/{schema}/{database}' }))
		).toEqual(['account_url', 'database', 'schema']);
		expect(urlPlaceholders(e('t', { url_template: true, mcp_url: 'https://{kibana_host}/api/mcp' }))).toEqual(['kibana_host']);
	});
	it('ignores entries that are not templates', () => {
		expect(urlPlaceholders(e('t', { mcp_url: 'https://mcp.example.com/{x}' }))).toEqual([]);
		expect(urlPlaceholders(e('t', { url_template: true }))).toEqual([]);
	});
	it('makes readable labels', () => {
		expect(placeholderLabel('kibana_host')).toBe('Kibana host');
		expect(placeholderLabel('your-n8n-host')).toBe('Your n8n host');
		expect(placeholderLabel('MAKE_ZONE')).toBe('Make zone');
	});
	it('validates a placeholder value', () => {
		expect(validatePlaceholder('Subdomain', 'acme')).toBeNull();
		expect(validatePlaceholder('Subdomain', '')).toMatch(/Enter/);
		expect(validatePlaceholder('Subdomain', 'a b')).toMatch(/valid/);
		expect(validatePlaceholder('Subdomain', '{x}')).toMatch(/valid/);
		expect(validatePlaceholder('Host', 'https://acme.example.com')).toMatch(/without https/);
	});
	it('opens a dialog for API keys and for templates, not for plain sign-in', () => {
		expect(needsDialog(catalog[0]!)).toBe(false);
		expect(needsDialog(catalog[1]!)).toBe(true);
		expect(needsDialog(catalog[3]!)).toBe(true);
		expect(needsDialog(e('t', { url_template: true, mcp_url: 'https://{h}/mcp' }))).toBe(true);
	});
});

describe('connector tool calls in the timeline', () => {
	it('reads gmail_send like a person would', () => {
		const detail = JSON.stringify({ to: 'sam@example.com', subject: 'Weekly update', body: 'secret body text' });
		const running = stepView({ title: 'x', tool: 'gmail_send', detail, state: 'running' });
		const done = stepView({ title: 'x', tool: 'gmail_send', detail, state: 'done' });
		expect(running?.label).toBe('Sending an email');
		expect(done?.label).toBe('Sent an email');
		expect(done?.icon).toBe('mail');
		expect(done?.sub).toContain('sam@example.com');
		expect(done?.sub).toContain('Weekly update');
		expect(done?.sub).not.toContain('secret body');
	});
	it('covers search and calendar tools', () => {
		expect(stepView({ title: '', tool: 'gmail_search', detail: '{"query":"from:me"}', state: 'done' })).toMatchObject({ label: 'Searched Gmail', sub: 'from:me' });
		expect(stepView({ title: '', tool: 'calendar_create_event', detail: '{"title":"Lunch"}', state: 'running' })).toMatchObject({ label: 'Creating an event', sub: 'Lunch', icon: 'calendar' });
		expect(stepView({ title: '', tool: 'github_create_issue', detail: '{"repo":"a/b","title":"Bug"}', state: 'done' })?.sub).toBe('a/b: Bug');
	});
	it('shows remote MCP tools as a connector call', () => {
		const info = connectorToolInfo('Notion__search_pages');
		expect(info?.connector).toBe('Notion');
		expect(info?.icon).toBe('plug');
		expect(stepView({ title: '', tool: 'Notion__search_pages', state: 'done' })?.label).toBe('Notion: search pages');
	});
	it('knows which tools have side effects', () => {
		for (const t of ['gmail_send', 'calendar_create_event', 'calendar_update_event', 'drive_upload', 'github_create_issue', 'github_comment'])
			expect(connectorToolInfo(t)?.sideEffect, t).toBe(true);
		for (const t of ['gmail_search', 'gmail_read', 'gmail_draft', 'calendar_list', 'drive_search', 'drive_read', 'github_search', 'github_read'])
			expect(connectorToolInfo(t)?.sideEffect, t).toBe(false);
		expect(connectorToolInfo('terminal')).toBeNull();
	});
	it('summarises what an approval will do', () => {
		const rows = approvalRows('gmail_send', { to: 'sam@example.com', subject: 'Hi', body: 'Hello there' });
		expect(rows.map((r) => r.label)).toEqual(['To', 'Subject', 'Message']);
		expect(approvalRows('gmail_send', null)).toEqual([]);
		const long = 'x'.repeat(5000);
		expect(approvalRows('gmail_send', { body: long })[0]?.value).toBe(long); // never silently truncated
		expect(approvalRows('calendar_create_event', { title: 'Lunch', start: '2026-11-12T12:00', attendees: ['a@x.com', 'b@x.com'] })).toEqual([
			{ label: 'Event', value: 'Lunch' },
			{ label: 'When', value: '2026-11-12T12:00' },
			{ label: 'Guests', value: 'a@x.com, b@x.com' }
		]);
	});
});

// The real catalog (repo root). Skipped when only web-panel/ is checked out.
import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
const catalogPath = resolve(process.cwd(), '../connectors-catalog/catalog.json');
describe.skipIf(!existsSync(catalogPath))('the real catalog', () => {
	const real = (existsSync(catalogPath) ? JSON.parse(readFileSync(catalogPath, 'utf-8')).connectors : []) as CatalogEntry[];
	it('every template entry has placeholders we can ask for', () => {
		const templates = real.filter((c) => c.url_template);
		expect(templates.length).toBeGreaterThan(0);
		for (const c of templates) expect(urlPlaceholders(c).length, c.id).toBeGreaterThan(0);
	});
	it('every entry can be shown (name, category, known kind)', () => {
		for (const c of real) {
			expect(c.name && c.category && c.description, c.id).toBeTruthy();
			expect(['remote_oauth', 'remote_key', 'node_local'], c.id).toContain(c.kind);
		}
	});
	it('searching an alias finds its connector', () => {
		expect(filterCatalog(real, 'jira', '').some((c) => c.id === 'atlassian-rovo')).toBe(true);
	});
});
