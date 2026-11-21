// Mock (VITE_MOCK=1) for the agent panel (docs/agent-panel-contract.md sections 3 and 7):
// GET/POST /api/tasks/{id}/agents, POST .../agents/{aid}/message|pause|resume|stop|retry and
// .../agents/pause-all|resume-all|stop-all, plus the "SEO for abc.com" demo: a task whose root
// agent fans out to 10 subagents that run with a concurrency of 8, stream tool steps and text,
// tick tokens and cost, ask one approval, fail once (timeout, retryable), write files, and end
// with a merged answer. Runs live in memory (a reload ends them, like the rest of the mock).
// Test hook: window.__synusMockAgents (the control calls received, oldest first).
import type { AgentAction, AgentFile, AgentStatus, AgentStep, FileInfo, Message, SubAgent, SyncKind, Task } from '../types';

type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
type OwnedTask = Task & { user_id: string };
type OwnedMessage = Message & { user_id: string };

export interface AgentsMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
	emit(uid: string, kind: SyncKind, payload: unknown, threadId?: string): void;
	/** sleep; resolves false once the run should stop (the demo passes the task's own wait) */
	wait(n: number): Promise<boolean>;
	/** the user's task (for supported:false on cloud tasks and task_finished on final ones) */
	getTask?(uid: string, taskId: string): Task | undefined;
	/** persist the final assistant message (so it survives a reload) */
	addMessage?(m: OwnedMessage): void;
	/** Bypass is on for the chat: helpers are auto-approved (autonomy contract, subagent_auto_approve) */
	bypass?(uid: string, threadId: string): boolean;
	/** store a file a helper wrote (so it carries file_id and can be downloaded) */
	addFile?(uid: string, f: { name: string; mime: string; content: string; task_id: string; thread_id: string }): FileInfo;
	/** start a new running task on a chat (follow-up runs) */
	startTask?(uid: string, threadId: string, title: string): OwnedTask;
}

/** the task's approval gate in mock.ts (its Ctx): POST /respond sets decision and calls wake */
export interface TaskGate {
	stopped: boolean;
	wake: (() => void) | null;
	decision: 'approve' | 'deny' | null;
	choice?: string;
	pendingId?: string;
}
export interface AgentsDemoCtx extends AgentsMockCtx {
	gate?: TaskGate;
}

export interface AgentControlCall {
	task_id: string;
	agent_id?: string;
	action: 'list' | 'spawn' | 'message' | 'pause' | 'resume' | 'stop' | 'retry' | 'pause_all' | 'resume_all' | 'stop_all' | 'followup';
	body: Body;
	at: number;
}

interface ScriptStep {
	title: string;
	tool: string;
	/** the tool's arguments (shown from the start) */
	detail: string;
	/** the tool's output preview (shown when the step ends) */
	result: string;
	ms: number;
	/** text the agent streams while this step runs */
	say?: string;
}
interface Script {
	role: string;
	steps: ScriptStep[];
	files: AgentFile[];
	summary: string;
	/** fail on this step index on the first attempt */
	failAt?: number;
	failError?: string;
	/** ask an approval after this step index */
	askAt?: number;
}

const ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;
const MODEL_RE = /^[A-Za-z0-9._:/@-]{1,128}$/;
const FINAL: AgentStatus[] = ['done', 'failed', 'stopped'];
const isFinal = (s: AgentStatus) => FINAL.includes(s);
const rid = (p: string) => `${p}_${Math.random().toString(36).slice(2, 10)}`;
const sleep = (n: number) => new Promise<void>((r) => setTimeout(r, n));
const runes = (s: string) => [...s].length;
const SLOTS = 16; // delegation.max_concurrent_children (default 16; spawn more to see "queued")

/** "args -> output" in a script detail is split into the step's detail (args) and result (output) */
const step = (title: string, tool: string, detail: string, ms: number, say?: string): ScriptStep => {
	const i = detail.indexOf(' -> ');
	const args = i >= 0 ? detail.slice(0, i) : detail;
	const out = i >= 0 ? detail.slice(i + 4) : (say?.trim() || (/write_file|patch|create_file/.test(tool) ? `Wrote ${detail}` : 'Done.'));
	return { title, tool, detail: args, result: out, ms, ...(say ? { say } : {}) };
};
const written = (path: string): AgentFile => ({ path, action: 'written' });
const read = (path: string): AgentFile => ({ path, action: 'read' });

/** the ten agents of the demo, in spawn order */
export const SEO_AGENTS: { name: string; goal: string; script: Script }[] = [
	{
		name: 'Crawl & site map',
		goal: 'Crawl abc.com, list every indexable URL and broken link, and build sitemap.xml',
		script: {
			role: 'leaf',
			askAt: 2,
			steps: [
				step('Fetching robots.txt', 'web_fetch', 'GET https://abc.com/robots.txt -> 200 (14 lines, sitemap not listed)', 1400, 'robots.txt allows everything except /cart and /account. '),
				step('Crawling abc.com (depth 3)', 'browser', 'browser_navigate https://abc.com -> 412 URLs, 9 redirects, 3 broken (404)', 3600, 'Found 412 indexable URLs. Three blog links return 404. '),
				step('Generating sitemap.xml', 'terminal', '$ python gen_sitemap.py --base https://abc.com --in seo/crawl.csv > seo/sitemap.xml', 1800, 'sitemap.xml is ready (412 URLs, lastmod from the crawl). ')
			],
			files: [written('seo/crawl.csv'), written('seo/sitemap.xml')],
			summary: 'Crawled 412 URLs: 3 broken links (404) on /blog and 9 redirect chains. sitemap.xml written to seo/sitemap.xml.'
		}
	},
	{
		name: 'Technical audit (Core Web Vitals)',
		goal: 'Run a technical SEO audit of abc.com: Core Web Vitals on mobile and desktop, indexability, HTTPS',
		script: {
			role: 'leaf',
			steps: [
				step('Running Lighthouse (mobile)', 'terminal', '$ npx lighthouse https://abc.com --form-factor=mobile --only-categories=performance,seo --output=json', 4200, 'Mobile performance score 58. LCP 3.8 s, the hero image is 1.2 MB and not lazy-loaded. '),
				step('Running Lighthouse (desktop)', 'terminal', '$ npx lighthouse https://abc.com --preset=desktop --output=json', 3000, 'Desktop is fine: score 91, CLS 0.02. '),
				step('Checking field data (CrUX)', 'web_fetch', 'POST https://chromeuxreport.googleapis.com/v1/records:queryRecord {"origin":"https://abc.com"}', 1600, 'Field data agrees: INP 240 ms at p75 on phones. '),
				step('Writing the audit', 'write_file', 'seo/audit.md (6 fixes, ordered by impact)', 1200)
			],
			files: [written('seo/audit.md')],
			summary: 'LCP 3.8 s on mobile (1.2 MB hero image), INP 240 ms, CLS fine. 6 fixes ordered by impact in seo/audit.md.'
		}
	},
	{
		name: 'Keyword research',
		goal: 'Find the keywords abc.com should target: volumes, difficulty, intent, grouped into clusters',
		script: {
			role: 'leaf',
			steps: [
				step('Collecting seed keywords', 'web_search', 'web_search "abc.com" products, "abc alternatives", "best abc tools"', 2200, 'Started from 36 seed terms taken from the site navigation and product pages. '),
				step('Pulling search volumes', 'web_fetch', 'GET https://api.keywords.example/v1/volume?country=us (1,240 keywords)', 3000, 'Expanded to 1,240 keywords with volume and difficulty. '),
				step('Clustering by intent', 'terminal', '$ python cluster.py seo/raw_keywords.json --k 18 --out seo/keywords.csv', 2600, 'Grouped them into 18 clusters; 42 terms have difficulty under 30 and volume over 500. '),
				step('Writing keywords.csv', 'write_file', 'seo/keywords.csv (1,240 rows)', 900)
			],
			files: [written('seo/keywords.csv')],
			summary: '1,240 keywords in 18 intent clusters; 42 priority terms (difficulty < 30, volume > 500) in seo/keywords.csv.'
		}
	},
	{
		name: 'Competitor gap analysis',
		goal: 'Find the 3 closest competitors of abc.com and the keywords and page types they win that abc.com does not',
		script: {
			role: 'leaf',
			steps: [
				step('Finding the closest competitors', 'web_search', 'web_search "abc.com competitors" + overlap of the top 50 keywords', 2400, 'The closest competitors are xyz.io, abctools.net and getabc.co. '),
				step('Reviewing competitor sites', 'browser', 'browser_navigate https://xyz.io/compare, https://abctools.net/pricing ...', 3800, 'All three have comparison pages and pricing guides; abc.com has neither. '),
				step('Comparing ranking keywords', 'terminal', '$ python gap.py seo/keywords.csv competitors.json > seo/gap.csv', 2400, 'They outrank abc.com on 310 keywords. ')
			],
			files: [written('seo/gap.csv')],
			summary: 'xyz.io, abctools.net and getabc.co outrank abc.com on 310 keywords; the biggest gaps are comparison pages and pricing guides (seo/gap.csv).'
		}
	},
	{
		name: 'On-page: titles & meta',
		goal: 'Check every page title, meta description and H1 on abc.com and write improved versions',
		script: {
			role: 'leaf',
			steps: [
				step('Reading titles and meta descriptions', 'browser', 'browser_snapshot on 412 URLs from seo/crawl.csv', 3200, 'Read 412 titles and descriptions. '),
				step('Finding duplicates and length issues', 'terminal', '$ python onpage.py seo/crawl.csv --max-title 60 --max-desc 155', 2000, '38 titles are duplicated and 61 pages have no meta description. '),
				step('Writing the rewrites', 'write_file', 'seo/meta-fixes.csv (99 rows)', 1800)
			],
			files: [read('seo/crawl.csv'), written('seo/meta-fixes.csv')],
			summary: '38 duplicate titles and 61 missing meta descriptions; rewrites for all 99 in seo/meta-fixes.csv.'
		}
	},
	{
		name: 'Content briefs',
		goal: 'Write content briefs for the top keyword clusters: target query, outline, questions to answer, internal links',
		script: {
			role: 'leaf',
			steps: [
				step('Reading the keyword clusters', 'read_file', 'seo/keywords.csv', 1200),
				step('Reviewing the current top results', 'web_search', 'web_search top 10 for 8 head terms', 3400, 'Looked at what ranks today for the 8 biggest clusters. '),
				step('Writing 8 briefs', 'write_file', 'seo/briefs/01-abc-alternatives.md ... seo/briefs/08-abc-pricing-guide.md', 3600, 'Each brief has the target query, an H2 outline, the questions to answer and 3 internal links. ')
			],
			files: [read('seo/keywords.csv'), written('seo/briefs/01-abc-alternatives.md'), written('seo/briefs/08-abc-pricing-guide.md')],
			summary: '8 content briefs for the top clusters in seo/briefs/ (alternatives, comparisons and a pricing guide first).'
		}
	},
	{
		name: 'Internal linking plan',
		goal: 'Map the internal links of abc.com, find orphan pages and suggest new links with anchor text',
		script: {
			role: 'leaf',
			steps: [
				step('Building the link graph', 'terminal', '$ python linkgraph.py seo/crawl.csv --out seo/links.json', 2600, '27 pages have no internal link pointing at them. '),
				step('Suggesting new links', 'terminal', '$ python suggest_links.py seo/links.json seo/keywords.csv > seo/internal-links.csv', 2200, 'Suggested 54 links with anchor text from the keyword clusters. ')
			],
			files: [read('seo/crawl.csv'), written('seo/internal-links.csv')],
			summary: '27 orphan pages; 54 suggested internal links with anchor text in seo/internal-links.csv.'
		}
	},
	{
		name: 'Schema markup',
		goal: 'Check the structured data on abc.com and write JSON-LD for the pages that miss it',
		script: {
			role: 'leaf',
			steps: [
				step('Checking structured data', 'browser', 'Rich Results Test: Organization ok, Product missing price and availability, no FAQ markup', 3000, 'Product pages miss price and availability; there is no FAQ markup. '),
				step('Writing JSON-LD', 'write_file', 'seo/schema/product.jsonld, seo/schema/faq.jsonld', 2000)
			],
			files: [written('seo/schema/product.jsonld'), written('seo/schema/faq.jsonld')],
			summary: 'Product schema lacks price and availability; JSON-LD for Product and FAQ in seo/schema/.'
		}
	},
	{
		name: 'Backlink audit',
		goal: 'Audit the backlink profile of abc.com: referring domains, anchor text, toxic links to disavow',
		script: {
			role: 'leaf',
			failAt: 1,
			failError: 'Timed out after 120 s waiting for the backlink API (api.backlinks.example).',
			steps: [
				step('Listing referring domains', 'web_fetch', 'GET https://api.backlinks.example/v1/domains/abc.com/referring?limit=5000', 2400, '1,830 referring domains. '),
				step('Pulling the backlink profile', 'web_fetch', 'GET https://api.backlinks.example/v1/domains/abc.com/links?limit=20000', 3400, 'Checking anchors and spam scores. '),
				step('Writing the disavow file', 'write_file', 'seo/disavow.txt (46 domains)', 1200)
			],
			files: [written('seo/disavow.txt')],
			summary: '1,830 referring domains; 46 toxic domains flagged in seo/disavow.txt (review before uploading it).'
		}
	},
	{
		name: 'Local SEO & GBP',
		goal: 'Check the Google Business Profile and local listings of abc.com (name, address, phone, hours, categories)',
		script: {
			role: 'leaf',
			steps: [
				step('Checking the Google Business Profile', 'browser', 'browser_navigate https://www.google.com/maps?q=abc.com', 2600, 'The profile has no opening hours and only 1 of 3 likely categories. '),
				step('Checking listings in directories', 'web_search', 'web_search "abc" address phone on Yelp, Bing Places, Apple Maps', 3000, 'The phone number differs on 4 directories. ')
			],
			files: [],
			summary: 'Business profile is missing opening hours and 2 categories; name/address/phone differ on 4 directories.'
		}
	},
	{
		name: 'Image SEO',
		goal: 'Check every image on abc.com for alt text, file size and modern formats, and list the fixes',
		script: {
			role: 'leaf',
			steps: [
				step('Listing images', 'terminal', '$ python images.py seo/crawl.csv --out seo/images.csv -> 1,104 images on 412 pages', 2400, '318 images have no alt text. '),
				step('Checking sizes and formats', 'terminal', '$ python image_weight.py seo/images.csv --max-kb 200 -> 96 images over 200 KB, 0 in WebP/AVIF', 2200, '96 images are over 200 KB and none use WebP. '),
				step('Writing the fix list', 'write_file', 'seo/image-fixes.csv (414 rows)', 1000)
			],
			files: [read('seo/crawl.csv'), written('seo/images.csv'), written('seo/image-fixes.csv')],
			summary: '318 images without alt text and 96 over 200 KB (none in WebP); fixes in seo/image-fixes.csv.'
		}
	},
	{
		name: 'Reporting dashboard',
		goal: 'Set up a weekly SEO report for abc.com: rankings for the priority keywords, traffic and Core Web Vitals',
		script: {
			role: 'leaf',
			steps: [
				step('Reading the priority keywords', 'read_file', 'seo/keywords.csv -> 42 priority terms', 1000),
				step('Pulling a first baseline', 'web_fetch', 'GET https://api.keywords.example/v1/rankings?domain=abc.com&terms=42 -> avg position 23.4, 3 terms in the top 10', 2600, 'Baseline: 3 of 42 priority terms rank in the top 10. '),
				step('Writing the report template', 'write_file', 'seo/weekly-report.md', 1400)
			],
			files: [read('seo/keywords.csv'), written('seo/weekly-report.md')],
			summary: 'Weekly report template in seo/weekly-report.md; baseline average position 23.4 with 3 of 42 priority terms in the top 10.'
		}
	}
];

/** downloadable stand-in content for a file a demo helper wrote */
export function mockFileContent(path: string, summary: string): { mime: string; content: string } {
	const name = path.split('/').pop() ?? path;
	if (name.endsWith('.csv'))
		return { mime: 'text/csv', content: `url,issue,fix\nhttps://abc.com/,${summary.replace(/,/g, ';')},see notes\nhttps://abc.com/blog,example row,example fix\n` };
	if (name.endsWith('.xml'))
		return { mime: 'application/xml', content: '<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n  <url><loc>https://abc.com/</loc></url>\n  <url><loc>https://abc.com/pricing</loc></url>\n</urlset>\n' };
	if (name.endsWith('.jsonld') || name.endsWith('.json'))
		return { mime: 'application/ld+json', content: JSON.stringify({ '@context': 'https://schema.org', '@type': name.startsWith('faq') ? 'FAQPage' : 'Product', name: 'abc' }, null, 2) };
	if (name.endsWith('.md')) return { mime: 'text/markdown', content: `# ${name.replace(/\.md$/, '')}\n\n${summary}\n\n- This file was written by a helper in the mock demo.\n` };
	return { mime: 'text/plain', content: `${summary}\n` };
}

interface DemoAgent {
	a: SubAgent;
	script: Script;
	paused: boolean;
	pauseShown: boolean;
	stopReq: boolean;
	inbox: string[];
	/** resolves a wait on an approval (stop wakes it too) */
	wake: (() => void) | null;
	/** a retry of this agent was started (it offers no second Retry) */
	retried?: boolean;
}
interface DemoRun {
	uid: string;
	task: OwnedTask;
	threadId: string;
	ctx: AgentsDemoCtx;
	agents: DemoAgent[];
	allPaused: boolean;
	finished: boolean;
	stopped: boolean;
	running: number;
}

const runs = new Map<string, DemoRun>();
const calls: AgentControlCall[] = [];

function canOf(d: DemoAgent, run: DemoRun): AgentAction[] {
	const s = d.a.status;
	if (s === 'paused') return ['resume', 'stop', 'message'];
	if (isFinal(s)) return run.finished || d.retried ? [] : ['retry'];
	return ['message', 'pause', 'stop'];
}

const pub = (t: OwnedTask): Task => {
	const { user_id: _u, ...rest } = t;
	return rest;
};

function emitTask(run: DemoRun, patch: Partial<Task>) {
	Object.assign(run.task, patch);
	run.ctx.emit(run.uid, 'task_update', pub(run.task), run.threadId);
}

function update(run: DemoRun, d: DemoAgent, patch: Partial<SubAgent>) {
	Object.assign(d.a, patch);
	d.a.can = canOf(d, run);
	run.ctx.emit(run.uid, 'agent_updated', { task_id: run.task.id, agent_id: d.a.id, patch: { ...patch, can: d.a.can } }, run.threadId);
}

function say(run: DemoRun, d: DemoAgent, role: 'agent' | 'user' | 'system', text: string) {
	if (role === 'agent') d.a.output = (d.a.output + text).slice(-64 * 1024);
	run.ctx.emit(run.uid, 'agent_message', { task_id: run.task.id, agent_id: d.a.id, line: { role, text, at: Date.now() } }, run.threadId);
}

function newAgent(run: DemoRun, init: { name?: string; goal: string; role: string; model?: string; retry_of?: string | null; attempt?: number; user_spawned?: boolean }): SubAgent {
	const n = run.agents.length + 1;
	return {
		id: rid('sa'),
		task_id: run.task.id,
		parent_id: null,
		kind: 'hermes',
		name: init.name || `Agent ${n}`,
		role: init.role,
		goal: init.goal,
		status: 'queued',
		current_step: '',
		steps: [],
		started_at: null,
		ended_at: null,
		tokens_in: 0,
		tokens_out: 0,
		cost_usd: 0,
		model: init.model || run.task.model || 'mock-model',
		summary: '',
		output: '',
		files: [],
		pending_approval: null,
		retry_of: init.retry_of ?? null,
		attempt: init.attempt ?? 1,
		user_spawned: !!init.user_spawned,
		can: ['message', 'pause', 'stop']
	};
}

function spawnDemoAgent(run: DemoRun, a: SubAgent, script: Script): DemoAgent {
	const d: DemoAgent = { a, script, paused: run.allPaused, pauseShown: false, stopReq: false, inbox: [], wake: null };
	run.agents.push(d);
	d.a.can = canOf(d, run);
	run.ctx.emit(run.uid, 'agent_spawned', { task_id: run.task.id, agent: { ...a, steps: [], output: '' } }, run.threadId);
	// what older panels see (the link keeps sending subagent_delta too)
	run.ctx.emit(run.uid, 'subagent_delta', { task_id: run.task.id, subagent_id: a.id, goal: a.goal, state: 'running' }, run.threadId);
	void runAgent(run, d);
	return d;
}

/** an agent that has not started yet (no slot): show paused/queued at once */
function showHold(run: DemoRun, d: DemoAgent) {
	if (d.a.started_at != null || isFinal(d.a.status)) return;
	const want: AgentStatus = d.paused ? 'paused' : 'queued';
	if (d.a.status !== want) update(run, d, { status: want });
}

/** true while the agent should go on; false when it or its task was stopped */
async function tick(run: DemoRun, d: DemoAgent, n: number): Promise<boolean> {
	for (let left = n; left > 0; left -= 100) {
		if (!(await run.ctx.wait(Math.min(100, left)))) {
			run.stopped = true;
			return false;
		}
		if (d.stopReq || run.stopped) return false;
	}
	return true;
}

/** the pause gate (before each tool call) and the steer inbox (at each iteration boundary) */
async function gate(run: DemoRun, d: DemoAgent): Promise<boolean> {
	while (d.paused) {
		if (!d.pauseShown) {
			d.pauseShown = true;
			update(run, d, { status: 'paused', current_step: '' });
		}
		if (!(await tick(run, d, 150))) return false;
	}
	if (d.pauseShown) {
		d.pauseShown = false;
		update(run, d, { status: 'running' });
	}
	while (d.inbox.length) {
		const text = d.inbox.shift() as string;
		if (!(await tick(run, d, 500))) return false;
		say(run, d, 'agent', `\n(Your note: "${text.slice(0, 120)}". I will take it into account.)\n`);
		d.a.tokens_in += 300;
	}
	return !d.stopReq && !run.stopped;
}

function addTokens(d: DemoAgent, inT: number, outT: number) {
	d.a.tokens_in += inT;
	d.a.tokens_out += outT;
	d.a.cost_usd = Math.round((d.a.tokens_in * 3e-6 + d.a.tokens_out * 15e-6) * 10000) / 10000;
}

async function acquireSlot(run: DemoRun, d: DemoAgent): Promise<boolean> {
	// queued while every slot is taken, or while pause-all holds new spawns
	while (run.running >= SLOTS || run.allPaused) {
		if (!(await tick(run, d, 200))) return false;
	}
	run.running++;
	return true;
}

async function finish(run: DemoRun, d: DemoAgent, status: 'done' | 'failed' | 'stopped', error?: string) {
	if (isFinal(d.a.status)) return;
	const runningStep = d.a.steps.find((s) => s.state === 'running');
	if (runningStep) {
		runningStep.state = status === 'done' ? 'done' : 'error';
		runningStep.elapsed_ms = Date.now() - runningStep.started_at;
		run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...runningStep } }, run.threadId);
	}
	d.a.status = status;
	d.a.ended_at = Date.now();
	d.a.current_step = '';
	d.a.pending_approval = null;
	if (status === 'done') d.a.summary = d.a.summary || d.script.summary;
	if (status === 'stopped') d.a.summary = d.a.summary || 'Stopped before it finished.';
	if (error) d.a.error = error;
	// like the link: a finished helper's written files are uploaded so they carry file_id
	if (run.ctx.addFile) {
		d.a.files = d.a.files.map((f) => {
			if (f.action !== 'written' || f.file_id) return f;
			const c = mockFileContent(f.path, d.a.summary || d.a.goal);
			const file = run.ctx.addFile!(run.uid, { name: f.path.split('/').pop() || f.path, mime: c.mime, content: c.content, task_id: run.task.id, thread_id: run.threadId });
			run.ctx.emit(run.uid, 'file', { task_id: run.task.id, agent_id: d.a.id, file }, run.threadId);
			return { ...f, file_id: file.id };
		});
	}
	d.a.can = canOf(d, run);
	run.ctx.emit(
		run.uid,
		'agent_finished',
		{
			task_id: run.task.id,
			agent_id: d.a.id,
			status,
			summary: d.a.summary,
			...(error ? { error } : {}),
			ended_at: d.a.ended_at,
			tokens_in: d.a.tokens_in,
			tokens_out: d.a.tokens_out,
			cost_usd: d.a.cost_usd,
			files: d.a.files
		},
		run.threadId
	);
	run.ctx.emit(run.uid, 'subagent_delta', { task_id: run.task.id, subagent_id: d.a.id, goal: d.a.goal, state: status === 'done' ? 'done' : 'error' }, run.threadId);
}

async function askApproval(run: DemoRun, d: DemoAgent): Promise<'approve' | 'deny' | null> {
	if (run.ctx.bypass?.(run.uid, run.threadId)) {
		// Bypass: helpers are auto-approved (subagent_auto_approve), no card
		const row: AgentStep = { step_id: `${d.a.id}-auto`, title: 'Allowed automatically: submit the sitemap', state: 'done', tool: 'approval', detail: 'Bypass is on for this chat', result: 'approved', started_at: Date.now(), elapsed_ms: 0 };
		d.a.steps.push(row);
		run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...row } }, run.threadId);
		return 'approve';
	}
	const g = run.ctx.gate;
	const id = rid('apr');
	run.ctx.emit(
		run.uid,
		'approval_request',
		{
			task_id: run.task.id,
			approval_id: id,
			agent_id: d.a.id,
			summary: 'Submit sitemap to Search Console?',
			command: 'POST https://www.googleapis.com/webmasters/v3/sites/https%3A%2F%2Fabc.com%2F/sitemaps/https%3A%2F%2Fabc.com%2Fsitemap.xml',
			choices: ['once', 'deny']
		},
		run.threadId
	);
	update(run, d, { status: 'waiting', pending_approval: id, current_step: 'Waiting for you: submit the sitemap?' });
	emitTask(run, { status: 'waiting' });
	if (g) {
		g.pendingId = id;
		g.decision = null;
	}
	// POST /respond wakes the task gate; stopping the agent wakes d.wake
	await new Promise<void>((r) => {
		d.wake = r;
		if (g) g.wake = r;
	});
	d.wake = null;
	const decision = g?.decision ?? null;
	if (g) {
		g.wake = null;
		g.pendingId = undefined;
		g.decision = null;
		if (g.stopped) run.stopped = true;
	}
	if (!run.stopped) emitTask(run, { status: 'running' });
	if (d.stopReq || run.stopped) return null;
	update(run, d, { status: 'running', pending_approval: null });
	return decision === 'approve' ? 'approve' : 'deny';
}

async function runAgent(run: DemoRun, d: DemoAgent) {
	if (!(await acquireSlot(run, d))) return finish(run, d, 'stopped');
	try {
		update(run, d, { status: d.paused ? 'paused' : 'running', started_at: Date.now() });
		d.pauseShown = d.paused;
		say(run, d, 'agent', `Starting: ${d.a.goal}.\n`);
		const steps = d.script.steps;
		for (let i = 0; i < steps.length; i++) {
			const s = steps[i] as ScriptStep;
			if (!(await gate(run, d))) return finish(run, d, 'stopped');
			const row: AgentStep = { step_id: `${d.a.id}-s${i + 1}`, title: s.title, state: 'running', tool: s.tool, detail: s.detail, started_at: Date.now(), elapsed_ms: 0 };
			d.a.steps.push(row);
			run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...row } }, run.threadId);
			addTokens(d, 1200 + Math.round(Math.random() * 2800), 150 + Math.round(Math.random() * 550));
			update(run, d, { current_step: s.title, tokens_in: d.a.tokens_in, tokens_out: d.a.tokens_out, cost_usd: d.a.cost_usd });
			// stream the step's text in a few chunks while the tool runs
			const words = (s.say ?? '').match(/\S+\s*/g) ?? [];
			const chunks = Math.max(1, Math.min(4, Math.ceil(words.length / 4)));
			for (let c = 0; c < chunks; c++) {
				if (!(await tick(run, d, s.ms / chunks))) return finish(run, d, 'stopped');
				const part = words.slice(Math.floor((c * words.length) / chunks), Math.floor(((c + 1) * words.length) / chunks)).join('');
				if (part) say(run, d, 'agent', part);
			}
			if (d.script.failAt === i && d.a.attempt === 1) {
				row.state = 'error';
				row.elapsed_ms = Date.now() - row.started_at;
				row.result = d.script.failError ?? 'Failed.';
				run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...row } }, run.threadId);
				say(run, d, 'agent', `\n${d.script.failError ?? 'Failed.'}\n`);
				return finish(run, d, 'failed', d.script.failError ?? 'Failed.');
			}
			row.state = 'done';
			row.elapsed_ms = Date.now() - row.started_at;
			row.result = s.result;
			run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...row } }, run.threadId);
			for (const f of d.script.files) {
				if ((s.detail.includes(f.path) || s.result.includes(f.path)) && !d.a.files.some((x) => x.path === f.path)) {
					d.a.files.push(f);
					update(run, d, { files: [...d.a.files] });
				}
			}
			if (d.script.askAt === i) {
				const answer = await askApproval(run, d);
				if (answer === null) return finish(run, d, 'stopped');
				if (answer === 'approve') {
					if (!(await gate(run, d))) return finish(run, d, 'stopped');
					const sub: AgentStep = { step_id: `${d.a.id}-submit`, title: 'Submitting the sitemap', state: 'running', tool: 'web_fetch', detail: 'PUT searchconsole sitemaps https://abc.com/sitemap.xml', started_at: Date.now(), elapsed_ms: 0 };
					d.a.steps.push(sub);
					run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...sub } }, run.threadId);
					update(run, d, { current_step: sub.title });
					if (!(await tick(run, d, 1500))) return finish(run, d, 'stopped');
					sub.state = 'done';
					sub.elapsed_ms = Date.now() - sub.started_at;
					sub.result = '204 No Content: Search Console accepted the sitemap';
					run.ctx.emit(run.uid, 'agent_step', { task_id: run.task.id, agent_id: d.a.id, step: { ...sub } }, run.threadId);
					say(run, d, 'agent', 'Search Console accepted sitemap.xml. ');
					d.a.summary = `${d.script.summary} Submitted to Search Console.`;
				} else {
					say(run, d, 'agent', 'Okay, I did not submit the sitemap. ');
					d.a.summary = `${d.script.summary} Not submitted to Search Console (you said no).`;
				}
			}
		}
		// files the steps did not name (reads) are reported at the end
		const missing = d.script.files.filter((f) => !d.a.files.some((x) => x.path === f.path));
		if (missing.length) d.a.files.push(...missing);
		await finish(run, d, 'done');
	} finally {
		run.running = Math.max(0, run.running - 1);
	}
}

/** a generic script for agents the user spawns from the panel */
function spawnScript(goal: string, role: string): Script {
	const short = goal.length > 60 ? `${goal.slice(0, 57)}...` : goal;
	const slug = goal.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40) || 'notes';
	return {
		role,
		steps: [
			step('Reading the goal and the work so far', 'read_file', 'seo/keywords.csv, seo/audit.md', 1400, 'Read what the other agents found so far. '),
			step(`Researching: ${short}`, 'web_search', `web_search ${JSON.stringify(short)}`, 3000, 'Collected the sources I need. '),
			step('Writing the result', 'write_file', `seo/${slug}.md`, 1800, 'Wrote it up. ')
		],
		files: [written(`seo/${slug}.md`)],
		summary: `Done: ${short} (seo/${slug}.md).`
	};
}

function finalAnswer(run: DemoRun): string {
	const latest = new Map<string, DemoAgent>();
	// a retried agent is reported by its last attempt
	for (const d of run.agents) {
		let root = d;
		while (root.a.retry_of) {
			const prev = run.agents.find((x) => x.a.id === root.a.retry_of);
			if (!prev) break;
			root = prev;
		}
		latest.set(root.a.id, d);
	}
	const rows = [...latest.values()];
	const ok = rows.filter((d) => d.a.status === 'done').length;
	const lines = rows.map((d) => {
		const mark = d.a.status === 'done' ? '' : d.a.status === 'failed' ? ' (failed)' : ' (stopped)';
		const text = d.a.status === 'done' ? d.a.summary : d.a.error || d.a.summary || 'No result.';
		return `- **${d.a.name}**${mark}: ${text}`;
	});
	return [
		`Here is the SEO plan for abc.com. ${ok} of ${rows.length} agents finished.`,
		'',
		...lines,
		'',
		'**Do first:** fix the mobile LCP (compress and lazy-load the hero image), add the 61 missing meta descriptions, then publish the comparison and pricing pages from the briefs. Everything is in the `seo/` folder on your server.'
	].join('\n');
}

/**
 * The "SEO for abc.com" demo (mock.ts runs it when the message matches /\bseo\b/i). Uses the
 * task's own wait (so Stop on the task stops it) and the task's approval gate for the one approval.
 */
export async function runAgentsDemo(ctx: AgentsDemoCtx, uid: string, task: OwnedTask, threadId: string): Promise<void> {
	const run: DemoRun = { uid, task, threadId, ctx, agents: [], allPaused: false, finished: false, stopped: false, running: 0 };
	runs.set(task.id, run);
	const tid = task.id;
	const rootStep = (id: string, title: string, tool: string, detail: string, state: 'running' | 'done' | 'error', elapsed: number) =>
		ctx.emit(uid, 'step', { task_id: tid, step_id: id, title, state, tool, detail, elapsed_ms: elapsed }, threadId);
	const end = (status: 'done' | 'stopped') => {
		run.finished = true;
		for (const d of run.agents) if (!isFinal(d.a.status)) void finish(run, d, 'stopped');
		emitTask(run, { status, finished_at: Date.now(), steps_done: task.steps_done });
	};

	rootStep('r1', 'Planning the SEO work', 'plan', `Goal: do the SEO for abc.com. Split into ${SEO_AGENTS.length} parallel workstreams.`, 'running', 0);
	if (!(await ctx.wait(1200))) return end('stopped');
	rootStep('r1', 'Planning the SEO work', 'plan', `Goal: do the SEO for abc.com. Split into ${SEO_AGENTS.length} parallel workstreams.`, 'done', 1200);
	task.steps_done += 1;
	const t0 = Date.now();
	const delegateDetail = `delegate_task: ${SEO_AGENTS.length} agents, up to ${SLOTS} at once`;
	rootStep('r2', `Delegating to ${SEO_AGENTS.length} helpers`, 'delegate_task', delegateDetail, 'running', 0);
	for (const spec of SEO_AGENTS) {
		if (run.stopped || !(await ctx.wait(250))) return end('stopped');
		spawnDemoAgent(run, newAgent(run, { name: spec.name, goal: spec.goal, role: spec.script.role }), spec.script);
	}
	// the root waits for its children; a short window after the last one lets the user retry or spawn
	const settle = async (): Promise<boolean> => {
		for (;;) {
			while (run.agents.some((d) => !isFinal(d.a.status))) if (!(await ctx.wait(250))) return false;
			if (!(await ctx.wait(3500))) return false;
			if (!run.agents.some((d) => !isFinal(d.a.status))) return true;
		}
	};
	if (!(await settle())) return end('stopped');
	rootStep('r2', `Delegating to ${SEO_AGENTS.length} helpers`, 'delegate_task', delegateDetail, 'done', Date.now() - t0);
	task.steps_done += 1;
	rootStep('r3', "Merging the agents' results", 'plan', `${run.agents.length} agent results`, 'running', 0);
	if (!(await ctx.wait(1500))) return end('stopped');
	if (!(await settle())) return end('stopped');
	rootStep('r3', "Merging the agents' results", 'plan', `${run.agents.length} agent results`, 'done', 1500);
	task.steps_done += 1;
	run.finished = true;
	const content = finalAnswer(run);
	const mid = rid('msg');
	const chunks = content.match(/[^\n]*\n?/g)?.filter(Boolean) ?? [content];
	for (const c of chunks) {
		ctx.emit(uid, 'delta', { task_id: tid, message_id: mid, text: c }, threadId);
		await sleep(60);
	}
	const msg: OwnedMessage = { id: mid, user_id: uid, thread_id: threadId, role: 'assistant', content, task_id: tid, created_at: Date.now() };
	ctx.addMessage?.(msg);
	const { user_id: _u, ...m } = msg;
	ctx.emit(uid, 'message', m, threadId);
	// final agents lose their Retry now that the task is over
	for (const d of run.agents) if (d.a.can.length) update(run, d, {});
	end('done');
}

const err = (ctx: AgentsMockCtx, status: number, code: string, message: string) => ctx.fail(status, code, message);

/** the follow-up run: read the helper's files again, then stream a short answer and finish */
async function runFollowup(
	ctx: AgentsMockCtx,
	uid: string,
	task: OwnedTask,
	threadId: string,
	f: { name: string; text: string; summary: string; files: string[] }
): Promise<void> {
	const pubT = (): Task => pub(task);
	const detail = f.files.length ? f.files.slice(0, 4).join(', ') : 'the earlier result';
	const s = { task_id: task.id, step_id: 'f1', title: `Picking up ${f.name}'s work`, tool: 'read_file', detail };
	ctx.emit(uid, 'step', { ...s, state: 'running', elapsed_ms: 0 }, threadId);
	await sleep(1200);
	ctx.emit(uid, 'step', { ...s, state: 'done', result: `Read ${f.files.length || 1} file(s)`, elapsed_ms: 1200 }, threadId);
	task.steps_done = 1;
	const first = f.summary.split(/(?<=\.)\s/)[0] ?? '';
	const content = [
		`**${f.name}**, picking up where I left off${first ? `: ${first}` : '.'}`,
		'',
		`About your note, “${f.text.length > 140 ? `${f.text.slice(0, 137)}...` : f.text}”: I went through ${f.files[0] ?? 'my notes'} again and updated it. Nothing else needed to change.`
	].join('\n');
	const mid = rid('msg');
	const words = content.match(/\S+\s*/g) ?? [content];
	for (let i = 0; i < words.length; i += 3) {
		ctx.emit(uid, 'delta', { task_id: task.id, message_id: mid, text: words.slice(i, i + 3).join('') }, threadId);
		await sleep(50);
	}
	const msg: OwnedMessage = { id: mid, user_id: uid, thread_id: threadId, role: 'assistant', content, task_id: task.id, created_at: Date.now() };
	ctx.addMessage?.(msg);
	const { user_id: _u, ...pm } = msg;
	ctx.emit(uid, 'message', pm, threadId);
	Object.assign(task, { status: 'done', finished_at: Date.now() });
	ctx.emit(uid, 'task_update', pubT(), threadId);
}

/** register the routes of contract section 3 (in-memory; only demo runs have agents) */
export function registerAgentsMock(ctx: AgentsMockCtx): AgentsMockCtx {
	const { route, json } = ctx;
	const log = (task_id: string, action: AgentControlCall['action'], body: Body, agent_id?: string) =>
		calls.push({ task_id, action, body: { ...body }, at: Date.now(), ...(agent_id ? { agent_id } : {}) });

	/** the run of a control call, or the error to answer with */
	const find = (uid: string, taskId: string): DemoRun | Response => {
		const r = runs.get(taskId);
		const run = r && r.uid === uid ? r : undefined;
		const t = run?.task ?? ctx.getTask?.(uid, taskId);
		if (!t) return err(ctx, 404, 'task_not_found', 'Task not found.');
		if (t.node_id === 'cloud') return err(ctx, 409, 'not_supported', 'Tasks on Synus cloud have no subagents.');
		if (run?.finished || t.status === 'done' || t.status === 'failed' || t.status === 'stopped')
			return err(ctx, 409, 'task_finished', 'This task has finished. Send a new message instead.');
		if (!run) return err(ctx, 409, 'not_supported', 'Only the SEO demo task has subagents in the mock.');
		return run;
	};
	const agentOf = (run: DemoRun, aid: string): DemoAgent | Response => {
		if (!ID_RE.test(aid)) return err(ctx, 400, 'invalid_agent_id', 'That agent id is not valid.');
		return run.agents.find((d) => d.a.id === aid) ?? err(ctx, 404, 'agent_not_found', 'No such agent in this task.');
	};
	const snap = (d: DemoAgent): SubAgent => ({ ...d.a, steps: [], output: '', files: [...d.a.files] });
	const validSpawn = (b: Body, needGoal: boolean): Response | null => {
		const goal = typeof b.goal === 'string' ? b.goal.trim() : '';
		if ((needGoal && !goal) || runes(goal) > 8000) return err(ctx, 400, 'invalid_goal', 'The goal must be 1 to 8000 characters.');
		if (b.name != null && (typeof b.name !== 'string' || runes(b.name) > 60)) return err(ctx, 400, 'invalid_name', 'The name can be up to 60 characters.');
		if (b.role != null && (typeof b.role !== 'string' || runes(b.role) > 40)) return err(ctx, 400, 'invalid_role', 'The role can be up to 40 characters.');
		if (b.model != null && (typeof b.model !== 'string' || !MODEL_RE.test(b.model))) return err(ctx, 400, 'invalid_model', 'That model name is not valid.');
		if (b.context != null && (typeof b.context !== 'string' || runes(b.context) > 8000)) return err(ctx, 400, 'invalid_context', 'The context can be up to 8000 characters.');
		return null;
	};

	route('GET', '/api/tasks/([^/]+)/agents', ({ uid, m }) => {
		const taskId = decodeURIComponent(m[1] as string);
		const run = runs.get(taskId);
		if (run && run.uid === uid) {
			log(taskId, 'list', {});
			return json(200, { agents: run.agents.map(snap), supported: true, all_paused: run.allPaused });
		}
		const t = ctx.getTask?.(uid, taskId);
		if (ctx.getTask && !t) return err(ctx, 404, 'task_not_found', 'Task not found.');
		return json(200, { agents: [], supported: t?.node_id !== 'cloud', all_paused: false });
	});

	route('POST', '/api/tasks/([^/]+)/agents', ({ uid, body, m }) => {
		const taskId = decodeURIComponent(m[1] as string);
		const run = find(uid, taskId);
		if (run instanceof Response) return run;
		const bad = validSpawn(body, true);
		if (bad) return bad;
		log(taskId, 'spawn', body);
		if (run.agents.filter((d) => !isFinal(d.a.status)).length >= 16) return err(ctx, 409, 'limit', 'Too many agents are running in this task.');
		const goal = String(body.goal).trim();
		const role = typeof body.role === 'string' ? body.role : 'leaf';
		const a = newAgent(run, { goal, role, name: body.name, model: body.model, user_spawned: true });
		const d = spawnDemoAgent(run, a, spawnScript(goal, role));
		return json(202, { agent: snap(d) });
	});

	const bulk = (action: 'pause_all' | 'resume_all' | 'stop_all') => {
		route('POST', `/api/tasks/([^/]+)/agents/${action.replace('_', '-')}`, ({ uid, body, m }) => {
			const taskId = decodeURIComponent(m[1] as string);
			const run = find(uid, taskId);
			if (run instanceof Response) return run;
			log(taskId, action, body);
			for (const d of run.agents) {
				if (isFinal(d.a.status)) continue;
				if (action === 'pause_all') d.paused = true;
				else if (action === 'resume_all') d.paused = false;
				else {
					d.stopReq = true;
					d.paused = false;
					d.wake?.();
				}
			}
			for (const d of run.agents) {
				if (isFinal(d.a.status)) continue;
				if (action === 'pause_all') say(run, d, 'system', 'Paused by you (pause all)');
				if (action === 'resume_all') say(run, d, 'system', 'Resumed by you (resume all)');
				if (action === 'stop_all') say(run, d, 'system', 'Stopped by you (stop all)');
			}
			run.allPaused = action === 'pause_all';
			for (const d of run.agents) if (!isFinal(d.a.status)) showHold(run, d);
			return json(202);
		});
	};
	bulk('pause_all');
	bulk('resume_all');
	bulk('stop_all');

	// message a helper after it finished: a new run on the same chat picks its work back up
	route('POST', '/api/tasks/([^/]+)/agents/([^/]+)/followup', ({ uid, body, m }) => {
		const taskId = decodeURIComponent(m[1] as string);
		const aid = decodeURIComponent(m[2] as string);
		const r = runs.get(taskId);
		const run = r && r.uid === uid ? r : undefined;
		const t = run?.task ?? ctx.getTask?.(uid, taskId);
		if (!t) return err(ctx, 404, 'task_not_found', 'Task not found.');
		if (t.node_id === 'cloud') return err(ctx, 409, 'not_supported', 'Tasks on Synus cloud have no helpers.');
		if (!ctx.startTask) return err(ctx, 409, 'not_supported', 'Follow-ups are not available in this mock.');
		// like the real hub, work from what the page sends; the in-memory demo run is gone after a reload
		let d: DemoAgent | undefined;
		if (run) {
			const got = agentOf(run, aid);
			if (got instanceof Response) return got;
			if (!isFinal(got.a.status)) return err(ctx, 409, 'agent_running', 'This helper is still working. Send it a message instead.');
			d = got;
		}
		const text = typeof body.text === 'string' ? body.text.trim() : '';
		if (!text || new TextEncoder().encode(text).length > 16384) return err(ctx, 400, 'invalid_text', 'Write a message (up to 16 KB).');
		log(taskId, 'followup', body, aid);
		const name = (typeof body.name === 'string' && body.name) || d?.a.name || 'Helper';
		const files: string[] = Array.isArray(body.files) ? body.files.map(String) : (d?.a.files ?? []).filter((f) => f.action === 'written').map((f) => f.path);
		const threadId = run?.threadId ?? (t as { thread_id?: string }).thread_id ?? '';
		const task = ctx.startTask(uid, threadId, `Follow-up · ${name}`);
		void runFollowup(ctx, uid, task, threadId, { name, text, summary: String(body.summary || d?.a.summary || ''), files });
		return json(202, { task_id: task.id });
	});

	route('POST', '/api/tasks/([^/]+)/agents/([^/]+)/(message|pause|resume|stop|retry)', ({ uid, body, m }) => {
		const taskId = decodeURIComponent(m[1] as string);
		const aid = decodeURIComponent(m[2] as string);
		const action = m[3] as 'message' | 'pause' | 'resume' | 'stop' | 'retry';
		const run = find(uid, taskId);
		if (run instanceof Response) return run;
		const d = agentOf(run, aid);
		if (d instanceof Response) return d;
		log(taskId, action, body, aid);
		const final = isFinal(d.a.status);
		if (action === 'retry') {
			if (!final) return err(ctx, 409, 'agent_running', 'This agent is still running. Stop it first.');
			const bad = validSpawn(body, false);
			if (bad) return bad;
			const goal = typeof body.goal === 'string' && body.goal.trim() ? body.goal.trim() : d.a.goal;
			const script = goal === d.a.goal ? d.script : { ...spawnScript(goal, d.a.role), summary: d.script.summary };
			const a = newAgent(run, { goal, role: d.a.role, model: body.model || d.a.model, retry_of: d.a.id, attempt: d.a.attempt + 1, name: d.a.name });
			say(run, d, 'system', `Retried as attempt ${a.attempt}`);
			const nd = spawnDemoAgent(run, a, script);
			// the old row cannot be retried twice
			d.retried = true;
			update(run, d, {});
			return json(202, { agent: snap(nd) });
		}
		if (final) return err(ctx, 409, 'agent_finished', 'This agent has already finished.');
		if (action === 'message') {
			const text = typeof body.text === 'string' ? body.text : '';
			if (!text.trim() || new TextEncoder().encode(text).length > 16384) return err(ctx, 400, 'invalid_text', 'Write a message (up to 16 KB).');
			d.inbox.push(text);
			say(run, d, 'user', text);
			return json(202, { status: 'queued' });
		}
		if (action === 'pause') {
			if (!d.paused) {
				d.paused = true;
				say(run, d, 'system', 'Paused by you');
				// a running agent stops at its next tool call; a queued one shows it right away
				showHold(run, d);
			}
			return json(202);
		}
		if (action === 'resume') {
			if (d.paused) {
				d.paused = false;
				say(run, d, 'system', 'Resumed by you');
				showHold(run, d);
			}
			return json(202);
		}
		// stop
		d.stopReq = true;
		d.paused = false;
		say(run, d, 'system', 'Stopped by you');
		d.wake?.();
		return json(202);
	});

	if (typeof window !== 'undefined') (window as unknown as { __synusMockAgents: AgentControlCall[] }).__synusMockAgents = calls;
	return ctx;
}
