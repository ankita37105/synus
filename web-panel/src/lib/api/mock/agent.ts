// Mock of the hub's agent-admin proxy: /api/nodes/{id}/agent/*, /agent-config and
// /platform-token. Dev/e2e only (VITE_MOCK=1). mock.ts registers these routes in its normal router
// (registerAgentMock) and keeps the per-node agent state in its persisted state (nodeAgents).
import type {
	AgentConfig,
	AgentJob,
	AgentJobRun,
	AgentMemoryFile,
	AgentSession,
	AgentSessionMessage,
	AgentSkill,
	AgentToolset,
	DoctorReport,
	GatewayPlatform,
	ModelOptions,
	PlatformStatus
} from '../types';

export interface NodeAgent {
	skills: AgentSkill[];
	toolsets: AgentToolset[];
	models: ModelOptions;
	sessions: (AgentSession & { messages: AgentSessionMessage[] })[];
	memory: AgentMemoryFile[];
	jobs: AgentJob[];
	runs: Record<string, AgentJobRun[]>;
	config: AgentConfig;
	platforms: PlatformStatus[];
}
export type AgentMockState = Record<string, NodeAgent>;
type State = AgentMockState;

/** Skills the mock "skill hub" can install. */
const HUB_SKILLS: AgentSkill[] = [
	{ name: 'cold-email-sequence', description: 'Write a short cold email sequence with follow-ups.', category: 'sales-crm' },
	{ name: 'technical-seo-audit', description: 'Audit a site for crawl, speed and markup issues.', category: 'seo' },
	{ name: 'meeting-notes-to-actions', description: 'Turn meeting notes into owners and next steps.', category: 'productivity' }
];

const now = () => Date.now();
const iso = (t: number) => new Date(t).toISOString();
let seq = 0;
const rid = (p: string) => `${p}_${now().toString(36)}${(seq++).toString(36)}${Math.random().toString(36).slice(2, 6)}`;

function seed(): NodeAgent {
	const t = now();
	const job1 = rid('job');
	return {
		skills: [
			{ name: 'web-research-report', description: 'Research a topic on the web and write a sourced report.', category: 'research', enabled: true, source: 'builtin' },
			{ name: 'docx-pdf-xlsx-generation', description: 'Create Word, PDF and Excel files.', category: 'docs', enabled: true, source: 'builtin' },
			{ name: 'itinerary-builder', description: 'Plan a day-by-day trip itinerary.', category: 'travel-planning', enabled: true, source: 'builtin' }
		],
		toolsets: [
			{ name: 'web', label: 'Web search', description: 'Search and read web pages', enabled: true, configured: true, tools: ['web_search', 'web_extract'] },
			{ name: 'terminal', label: 'Terminal', description: 'Run shell commands on the server', enabled: true, configured: true, tools: ['terminal', 'process'] },
			{ name: 'file', label: 'Files', description: 'Read and write files', enabled: true, configured: true, tools: ['read_file', 'write_file', 'patch', 'search_files'] },
			{ name: 'browser', label: 'Browser', description: 'Drive a headless browser', enabled: false, configured: false, tools: ['browser_navigate', 'browser_click'] },
			{ name: 'image_gen', label: 'Image generation', description: 'Make images from a prompt', enabled: false, configured: true, tools: ['image_generate'] },
			{ name: 'cronjob', label: 'Scheduled jobs', description: 'Create and manage recurring jobs', enabled: true, configured: true, tools: ['cronjob'] }
		],
		models: {
			providers: [
				{ slug: 'openai', name: 'OpenAI', models: ['gpt-4.1', 'gpt-4.1-mini'], configured: true },
				{ slug: 'anthropic', name: 'Anthropic', models: ['claude-sonnet-5-5', 'claude-haiku-4-5'], configured: true },
				{ slug: 'openrouter', name: 'OpenRouter', models: ['deepseek/deepseek-chat'], configured: false }
			],
			current_provider: 'openai',
			current_model: 'gpt-4.1'
		},
		sessions: [
			{
				id: 'ses_a1', title: 'Set up nginx for my blog', source: 'api_server', model: 'gpt-4.1', message_count: 2,
				started_at: iso(t - 86_400_000), last_active: iso(t - 80_000_000),
				messages: [
					{ role: 'user', content: 'Set up nginx for my blog', timestamp: iso(t - 86_400_000) },
					{ role: 'assistant', content: 'Done. nginx now serves ~/synus/projects/blog on port 80.', timestamp: iso(t - 80_000_000) }
				]
			},
			{
				id: 'ses_b2', title: 'Nightly backup of ~/synus/projects', source: 'cron', model: 'gpt-4.1-mini', message_count: 1,
				started_at: iso(t - 3_600_000), last_active: iso(t - 3_500_000),
				messages: [{ role: 'assistant', content: 'Backup finished: 42 files, 3.1 MB.', timestamp: iso(t - 3_500_000) }]
			}
		],
		memory: [
			{ name: 'MEMORY.md', content: '- The blog lives in ~/synus/projects/blog\n- nginx config: /etc/nginx/sites-enabled/blog', limit: 2200, updated_at: iso(t - 80_000_000) },
			{ name: 'USER.md', content: '- Prefers short answers\n- Time zone: Europe/Berlin', limit: 1375, updated_at: iso(t - 80_000_000) }
		],
		jobs: [
			{
				id: job1, name: 'Nightly backup of ~/synus/projects', prompt: 'Back up ~/synus/projects to ~/backups and keep the last 7.',
				schedule: { kind: 'cron', expr: '0 2 * * *', display: '0 2 * * *' }, schedule_display: '0 2 * * *',
				enabled: true, state: 'scheduled', next_run_at: iso(t + 5 * 3_600_000), last_run_at: iso(t - 3_600_000),
				last_status: 'ok', last_error: null, skills: [], deliver: 'synus', repeat: { times: null, completed: 12 }
			},
			{
				id: rid('job'), name: 'Weekly dependency update check', prompt: 'Check the projects for outdated dependencies and list them.',
				schedule: { kind: 'cron', expr: '0 9 * * 1', display: '0 9 * * 1' }, schedule_display: '0 9 * * 1',
				enabled: false, state: 'paused', next_run_at: null, last_run_at: null, last_status: null, last_error: null,
				skills: [], deliver: 'synus', repeat: { times: null, completed: 0 }
			}
		],
		runs: {
			[job1]: [
				{ id: rid('run'), started_at: iso(t - 3_600_000), finished_at: iso(t - 3_500_000), status: 'ok', preview: 'Backup finished: 42 files, 3.1 MB.' },
				{ id: rid('run'), started_at: iso(t - 90_000_000), finished_at: iso(t - 89_900_000), status: 'error', error: 'Disk full on /home' }
			]
		},
		config: {
			approvals: { mode: 'smart', timeout: 300, allow_always: true, cron: 'queue_to_chat' },
			model: { provider: 'openai', default: 'gpt-4.1' },
			disabled_toolsets: ['browser', 'image_gen'],
			platforms: { telegram: { enabled: false }, discord: { enabled: false }, slack: { enabled: false } }
		},
		platforms: [
			{ platform: 'telegram', token_set: false, enabled: false, state: 'not_configured', pending_pairings: [], approved_users: 0 },
			{ platform: 'discord', token_set: false, enabled: false, state: 'not_configured', pending_pairings: [], approved_users: 0 },
			{ platform: 'slack', token_set: false, enabled: false, state: 'not_configured', pending_pairings: [], approved_users: 0 }
		]
	};
}

function load(): State {
	return ctx.state();
}
function save(_s: State) {
	ctx.save();
}

// ---- test hooks ----
let failNext: { re: RegExp; status: number; code: string; message: string } | null = null;
let lastTokenPush: unknown = null;
/** Slack: which of its two tokens a server has (per node) */
const slackHave = new Map<string, { SLACK_BOT_TOKEN: boolean; SLACK_APP_TOKEN: boolean }>();

function json(status: number, body?: unknown): Response {
	return new Response(status === 204 ? null : JSON.stringify(body ?? {}), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}
const jsonFail = (status: number, code: string, message: string) => json(status, { error: { code, message } });

const SCHEDULE_RE = /^((\S+\s+){4}\S+|every\s+\d+\s*[mhd]|\d+\s*[mhd])$/i;
function syncPlatform(a: NodeAgent, p: GatewayPlatform) {
	const st = a.platforms.find((x) => x.platform === p)!;
	const enabled = !!a.config.platforms?.[p]?.enabled;
	st.enabled = enabled;
	if (!st.token_set) st.state = 'not_configured';
	else if (!enabled) st.state = 'disabled';
	else {
		st.state = 'connected';
		st.bot_name = p === 'telegram' ? '@synus_mock_bot' : p === 'slack' ? 'synus-mock' : 'Synus Mock#0420';
		if ((st.pending_pairings ?? []).length === 0 && !st.approved_users)
			st.pending_pairings = [{ code: 'K7Q2XM9P', user: p === 'telegram' ? '@ada' : p === 'slack' ? 'ada' : 'ada#1815', created_at: iso(now()) }];
	}
}

function jobBody(b: Record<string, unknown>, partial: boolean): string | null {
	if (!partial || 'name' in b) {
		const name = String(b.name ?? '').trim();
		if (!name) return 'Name is required';
		if (name.length > 200) return 'Name must be ≤ 200 characters';
	}
	if (!partial || 'schedule' in b) {
		const s = String(b.schedule ?? '').trim();
		if (!s) return 'Schedule is required';
		if (!SCHEDULE_RE.test(s)) return `Invalid schedule '${s}'. Use a cron expression like "0 2 * * *" or "every 2h".`;
	}
	if ('prompt' in b && String(b.prompt ?? '').length > 5000) return 'Prompt must be ≤ 5000 characters';
	return null;
}
const sched = (s: string) => ({ kind: /\s/.test(s.trim()) && !/^every/i.test(s) ? 'cron' : 'interval', expr: s.trim(), display: s.trim() });

/** Returns null when the path is not one of ours. */
const AGENT_PATH = '/api/nodes/([^/]+)/(agent/(.+)|agent-config|platform-token(?:/([^/]+))?)';

async function agentMockHandle(uid: string, method: string, body: Record<string, unknown>, m: RegExpMatchArray): Promise<Response> {
	const pathname = m[0];
	const nodeId = decodeURIComponent(m[1]!);
	const node = await ctx.getNode(uid, nodeId);
	if (!node) return jsonFail(404, 'not_found', 'Server not found.');
	if (failNext && failNext.re.test(pathname)) {
		const f = failNext;
		failNext = null;
		return jsonFail(f.status, f.code, f.message);
	}
	if (node.status !== 'online')
		return jsonFail(409, 'node_offline', 'Your server is offline. Changes to the agent need it online.');

	const S = load();
	const a = (S[nodeId] ??= seed());
	if (!a.platforms.some((x) => x.platform === 'slack')) {
		// state saved before Slack existed
		a.platforms.push({ platform: 'slack', token_set: false, enabled: false, state: 'not_configured', pending_pairings: [], approved_users: 0 });
		a.config.platforms = { ...a.config.platforms, slack: { enabled: false } };
	}
	const isAgent = m[2]!.startsWith("agent/");
	// like the hub proxy: what the agent answered rides in {status, body} (HTTP 200)
	const wrap = (status: number, out?: unknown) => (isAgent ? json(200, status === 204 ? { status } : { status, body: out ?? {} }) : json(status, out));
	const fail = (status: number, code: string, message: string) => (isAgent ? wrap(status, { error: { code, message } }) : jsonFail(status, code, message));
	const done = (status: number, out?: unknown) => {
		save(S);
		return wrap(status, out);
	};

	if (m[2] === 'agent-config') {
		// GET -> {values}; PUT {values} -> {applied, restart_pending} (wire.AgentConfigKeys)
		const flat = (): Record<string, unknown> => ({
			'approvals.mode': a.config.approvals.mode,
			'approvals.timeout': a.config.approvals.timeout,
			'approvals.allow_always': a.config.approvals.allow_always !== false,
			'approvals.cron_mode': a.config.approvals.cron ?? 'queue_to_chat',
			disabled_toolsets: a.config.disabled_toolsets,
			'platforms.telegram.enabled': !!a.config.platforms?.telegram?.enabled,
			'platforms.discord.enabled': !!a.config.platforms?.discord?.enabled,
			'platforms.slack.enabled': !!a.config.platforms?.slack?.enabled,
			'delegation.max_concurrent_children': a.config.delegation?.max_concurrent_children ?? 16
		});
		if (method === 'GET') return done(200, { values: flat() });
		if (method !== 'PUT') return fail(405, 'method_not_allowed', 'Method not allowed.');
		const values = (body.values ?? {}) as Record<string, unknown>;
		const allowed = new Set([...Object.keys(flat()), 'platform_toolsets', 'delegation.enabled', 'web.backend', 'mcp_servers']);
		for (const k of Object.keys(values)) if (!allowed.has(k)) return fail(400, 'config_key_not_allowed', `“${k}” cannot be changed from Synus.`);
		const ap = a.config.approvals;
		if ('approvals.mode' in values) {
			if (!['smart', 'manual', 'off'].includes(String(values['approvals.mode']))) return fail(400, 'invalid_value', 'Unknown approval mode.');
			ap.mode = values['approvals.mode'] as AgentConfig['approvals']['mode'];
		}
		if ('approvals.timeout' in values) {
			const t = values['approvals.timeout'];
			if (!Number.isInteger(t) || (t as number) < 0 || (t as number) > 3600)
				return fail(400, 'invalid_value', 'The approval wait must be between 0 and 3600 seconds.');
			ap.timeout = t as number;
		}
		if ('delegation.max_concurrent_children' in values) {
			const n = values['delegation.max_concurrent_children'];
			if (!Number.isInteger(n) || (n as number) < 1 || (n as number) > 32)
				return fail(400, 'invalid_value', 'Helpers at once must be a whole number from 1 to 32.');
			a.config.delegation = { ...(a.config.delegation ?? {}), max_concurrent_children: n as number };
		}
		if ('approvals.allow_always' in values) ap.allow_always = values['approvals.allow_always'] === true;
		if ('approvals.cron_mode' in values) {
			if (!['queue_to_chat', 'deny'].includes(String(values['approvals.cron_mode']))) return fail(400, 'invalid_value', 'Unknown choice.');
			ap.cron = values['approvals.cron_mode'] as AgentConfig['approvals']['cron'];
		}
		if (Array.isArray(values.disabled_toolsets)) {
			a.config.disabled_toolsets = (values.disabled_toolsets as unknown[]).map(String);
			for (const t of a.toolsets) t.enabled = !a.config.disabled_toolsets.includes(t.name);
		}
		for (const p of ['telegram', 'discord', 'slack'] as const) {
			const k = `platforms.${p}.enabled`;
			if (!(k in values)) continue;
			const st = a.platforms.find((x) => x.platform === p)!;
			if (values[k] === true && !st.token_set) return fail(409, 'token_missing', 'Add the bot token first.');
			a.config.platforms = { ...a.config.platforms, [p]: { enabled: values[k] === true } };
			syncPlatform(a, p);
		}
		const restart = Object.keys(values).some((k) => k.startsWith('platforms.'));
		return done(200, { applied: Object.keys(values), restart_pending: restart });
	}

	if (m[2]!.startsWith('platform-token')) {
		if (method !== 'POST') return fail(405, 'method_not_allowed', 'Method not allowed.');
		const tokenPlatform = String(body.platform ?? '');
		// Slack has two tokens (bot + Socket Mode app token); the status counts as set only with both
		if (!['telegram', 'discord', 'slack', 'slack_app'].includes(tokenPlatform)) return fail(400, 'invalid_value', 'Unknown platform.');
		const platform = (tokenPlatform === 'slack_app' ? 'slack' : tokenPlatform) as GatewayPlatform;
		const st = a.platforms.find((x) => x.platform === platform)!;
		const sealed = String(body.sealed ?? '');
		if (!/^[A-Za-z0-9+/=]{60,}$/.test(sealed)) return fail(400, 'invalid_envelope', 'The token must be sealed to this server.');
		lastTokenPush = JSON.parse(JSON.stringify(body));
		if (platform === 'slack') {
			const have = slackHave.get(nodeId) ?? { SLACK_BOT_TOKEN: false, SLACK_APP_TOKEN: false };
			have[tokenPlatform === 'slack_app' ? 'SLACK_APP_TOKEN' : 'SLACK_BOT_TOKEN'] = true;
			slackHave.set(nodeId, have);
			const both = have.SLACK_BOT_TOKEN && have.SLACK_APP_TOKEN;
			st.token_set = both;
			st.tokens_set = both ? undefined : { ...have }; // like the agent: only while one is missing
		} else st.token_set = true;
		syncPlatform(a, platform);
		return done(202, {});
	}

	// ---- the agent_api allowlist (wire.AgentAPIRoutes) ----
	const p = '/' + m[3]!;
	const seg = p.slice(1).split('/').map(decodeURIComponent);
	const GET = method === 'GET';

	if ((p === '/v1/skills' || p === '/synus/skills') && GET) return done(200, { object: 'list', data: a.skills, skills: a.skills });
	if (p === '/synus/skills/install' && method === 'POST') {
		const name = String(body.name ?? body.url ?? '').trim();
		if (a.skills.some((s) => s.name === name)) return fail(409, 'skill_exists', `“${name}” is already installed.`);
		const hub = HUB_SKILLS.find((s) => s.name === name);
		if (!hub) return fail(404, 'skill_not_found', `No skill called “${name}” in the Synus skill hub.`);
		const skill = { ...hub, enabled: true, source: 'hub' };
		a.skills.push(skill);
		return done(200, { ok: true, status: 'installed', name, skill });
	}
	if (seg[0] === 'synus' && seg[1] === 'skills' && seg.length === 3 && method === 'DELETE') {
		if (!a.skills.some((s) => s.name === seg[2])) return fail(404, 'not_found', 'Skill not found.');
		a.skills = a.skills.filter((s) => s.name !== seg[2]);
		return done(204);
	}
	if (p === '/v1/toolsets' && GET) return done(200, { object: 'list', platform: 'api_server', data: a.toolsets });
	if (p === '/api/model/options' && GET) return done(200, a.models);
	if (seg[0] === 'api' && seg[1] === 'sessions') {
		// the agent keeps cron runs as sessions (id cron_<jobId>_<time>); that is the run history
		const cronSessions = a.jobs.flatMap((j) =>
			(a.runs[j.id] ?? []).map((r) => ({
				id: `cron_${j.id}_${r.id}`, title: `cron ${j.id}`, source: 'cron', model: a.models.current_model,
				started_at: r.started_at, ended_at: r.finished_at ?? null,
				end_reason: r.status === 'error' ? `error: ${r.error ?? 'failed'}` : 'complete', preview: r.preview ?? r.error ?? '',
				message_count: 1, last_active: r.finished_at ?? r.started_at
			}))
		);
		if (seg.length === 2 && GET)
			return done(200, { sessions: [...a.sessions.map(({ messages: _m, ...s }) => s), ...cronSessions] });
		const s = a.sessions.find((x) => x.id === seg[2]);
		if (!s) return fail(404, 'not_found', 'Session not found.');
		if (seg.length === 4 && seg[3] === 'messages' && GET) return done(200, { messages: s.messages });
		if (seg.length === 3 && method === 'DELETE') {
			a.sessions = a.sessions.filter((x) => x.id !== s.id);
			return done(204);
		}
	}
	if (p === '/synus/memory') {
		const byTarget = (t: 'memory' | 'user') => a.memory[t === 'memory' ? 0 : 1]!;
		if (GET)
			return done(200, {
				files: { memory: { name: byTarget('memory').name }, user: { name: byTarget('user').name } },
				memory: { content: byTarget('memory').content },
				user: { content: byTarget('user').content },
				limits: { memory: byTarget('memory').limit, user: byTarget('user').limit }
			});
		if (method === 'PUT') {
			const t = body.target === 'user' ? 'user' : 'memory';
			const f = byTarget(t);
			const content = String(body.content ?? '');
			if (f.limit && content.length > f.limit) return fail(422, 'memory_rejected', `${f.name} can hold at most ${f.limit} characters.`);
			f.content = content;
			f.updated_at = iso(now());
			return done(200, { ok: true, target: t, chars: content.length });
		}
	}
	if (seg[0] === 'api' && seg[1] === 'jobs') {
		if (seg.length === 2 && GET) return done(200, { jobs: a.jobs });
		if (seg.length === 2 && method === 'POST') {
			const bad = jobBody(body, false);
			if (bad) return fail(400, 'invalid_job', bad);
			const s = String(body.schedule).trim();
			const paused = body.enabled === false;
			const job: AgentJob = {
				id: rid('job'), name: String(body.name).trim(), prompt: String(body.prompt ?? ''), schedule: sched(s), schedule_display: s,
				enabled: !paused, state: paused ? 'paused' : 'scheduled', next_run_at: paused ? null : iso(now() + 3_600_000),
				last_run_at: null, last_status: null, last_error: null, skills: (body.skills as string[]) ?? [], deliver: 'synus',
				repeat: { times: (body.repeat as number) ?? null, completed: 0 }
			};
			a.jobs.push(job);
			return done(200, { job });
		}
		const j = a.jobs.find((x) => x.id === seg[2]);
		if (!j) return fail(404, 'not_found', 'Job not found.');
		if (seg.length === 3 && GET) return done(200, { job: j });
		if (seg.length === 3 && method === 'PATCH') {
			const bad = jobBody(body, true);
			if (bad) return fail(400, 'invalid_job', bad);
			if ('name' in body) j.name = String(body.name).trim();
			if ('prompt' in body) j.prompt = String(body.prompt ?? '');
			if ('schedule' in body) {
				const s = String(body.schedule).trim();
				j.schedule = sched(s);
				j.schedule_display = s;
			}
			return done(200, { job: j });
		}
		if (seg.length === 3 && method === 'DELETE') {
			a.jobs = a.jobs.filter((x) => x.id !== j.id);
			delete a.runs[j.id];
			return done(200, { ok: true });
		}
		if (seg.length === 4 && method === 'POST') {
			if (seg[3] === 'pause') Object.assign(j, { enabled: false, state: 'paused', next_run_at: null });
			else if (seg[3] === 'resume') Object.assign(j, { enabled: true, state: 'scheduled', next_run_at: iso(now() + 3_600_000) });
			else if (seg[3] === 'run') {
				const t = now();
				j.last_run_at = iso(t);
				j.last_status = 'ok';
				j.last_error = null;
				(a.runs[j.id] ??= []).unshift({ id: rid('run'), started_at: iso(t), finished_at: iso(t + 1500), status: 'ok', preview: `Ran “${j.name}” now.` });
				if (j.repeat) j.repeat.completed += 1;
			} else return fail(404, 'not_found', 'No such action.');
			return done(200, { job: j });
		}
	}
	if (p === '/synus/doctor' && GET) {
		return done(200, {
			ok: false,
			checks: [
				{ name: 'Agent API', ok: true, detail: 'Answering on 127.0.0.1:8650' },
				{ name: 'Model key', ok: true, detail: `${a.config.model?.provider ?? 'openai'} key works` },
				{ name: 'Disk space', ok: true, detail: '74 GB free' },
				// "status" is optional on top of the contract's ok: an optional part that is missing is a warning
				{ name: 'Browser libraries', ok: false, status: 'warn', detail: 'Not installed. Re-run the installer with --with-browser to use the browser tool.' }
			]
		});
	}
	if (p === '/synus/platforms' && GET)
		return done(200, {
			platforms: a.platforms.map((s) => ({ name: s.platform, configured: s.token_set, enabled: s.enabled, state: s.state, error: s.error ?? undefined, tokens_set: s.tokens_set }))
		});
	return fail(404, 'not_found', `No agent route for ${method} ${p}`);
}

export interface AgentMockCtx {
	/** authenticated route (path is a regex source, anchored) */
	route(method: string, path: string, h: (a: { uid: string; body: Record<string, any>; m: RegExpMatchArray }) => Promise<Response> | Response): void;
	getNode(uid: string, id: string): { id: string; status: string } | undefined;
	/** per-node agent state, persisted with the rest of the mock state */
	state(): AgentMockState;
	save(): void;
}
let ctx!: AgentMockCtx;

/** Called once by mock.ts with its router and persisted state. */
export function registerAgentMock(c: AgentMockCtx) {
	ctx = c;
	for (const method of ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'])
		ctx.route(method, AGENT_PATH, ({ uid, body, m }) => agentMockHandle(uid, method, body, m));
	if (typeof window !== 'undefined') installHooks();
}

function installHooks() {
	(window as unknown as { __synusAgentMock: unknown }).__synusAgentMock = {
		reset: () => {
			const st = ctx.state();
			for (const k of Object.keys(st)) delete st[k];
			ctx.save();
		},
		state: (nodeId: string) => load()[nodeId] ?? null,
		/** make the next call whose path matches `pattern` fail */
		failNext(pattern: string, status: number, code: string, message: string) {
			failNext = { re: new RegExp(pattern), status, code, message };
		},
		/** the last body POSTed to /platform-token (to prove only ciphertext was sent) */
		lastTokenPush: () => lastTokenPush
	};
}
