// Mock (VITE_MOCK=1) for the Phase 4 bot endpoints:
//   GET/PUT /api/bots/{id}/rules, GET /api/bots/{id}/connectors, PUT /api/bots/{id}/connectors/{cid},
//   GET /api/bots/{id}/reviews?before=&limit=, POST /api/transcribe (multipart `audio`),
//   and a minimal GET /api/bots (names only) unless the bot mock already registered one.
// Per user and bot, rules and connector access are kept in localStorage (synus.mock.botcontrols).
// Reviews are seeded on first read: a Bypass block, a reviewer escalate, allow-list and cache approvals,
// and enough older rows to page with `before`.
// Test hooks (testHooks.ts): setTranscribeFail(message|null), setBotConnectorFail(bool), lastAudio().
import { json, fail } from './state';
import { route, routes } from './router';
import type { BotConnector, BotReview, BotRules } from '../types';

export const MOCK_BOTS = [
	{ id: 'bot-gus', name: 'Gus' },
	{ id: 'bot-ana', name: 'Analytics Agent' },
	{ id: 'bot-ron', name: 'Rankem Engineer' }
];

const KEY = 'synus.mock.botcontrols';
interface Store {
	rules: Record<string, BotRules>;
	access: Record<string, Record<string, BotConnector['access']>>;
}
const load = (): Store => {
	try {
		const s = JSON.parse(localStorage.getItem(KEY) ?? '{}') as Partial<Store>;
		return { rules: s.rules ?? {}, access: s.access ?? {} };
	} catch {
		return { rules: {}, access: {} };
	}
};
const store: Store = load();
const persist = () => {
	try {
		localStorage.setItem(KEY, JSON.stringify(store));
	} catch {
		/* ignore */
	}
};

export const controlHooks = {
	transcribeFail: null as string | null,
	/** an older hub: POST /api/transcribe answers 501 */
	transcribeMissing: false,
	connectorFail: false,
	/** what the last transcribe call carried: blob size and type */
	lastAudio: null as { size: number; type: string } | null
};

const CONNECTORS: Omit<BotConnector, 'access'>[] = [
	{ connector_id: 'con-gmail', name: 'Gmail', type: 'google' },
	{ connector_id: 'con-github', name: 'GitHub', type: 'github' },
	{ connector_id: 'con-notion', name: 'Notion', type: 'notion' }
];
const DEFAULT_ACCESS: Record<string, BotConnector['access']> = { 'con-gmail': 'read', 'con-github': 'off', 'con-notion': 'off' };

const MIN = 60_000;
function seedReviews(botId: string): BotReview[] {
	const now = Date.now();
	const r = (i: number, p: Partial<BotReview>): BotReview => ({
		id: `rev-${botId}-${i}`,
		tool: 'bash',
		summary: '',
		verdict: 'approve',
		source: 'reviewer',
		reason: '',
		model: 'mock-model',
		bypass: false,
		where: 'node',
		task_id: `tsk-${i}`,
		thread_id: `thr-${i}`,
		created_at: now - i * 7 * MIN,
		...p
	});
	const head: BotReview[] = [
		r(1, { tool: 'bash', summary: 'psql production -c "DROP TABLE orders"', verdict: 'deny', source: 'block_list', reason: 'Matches your block list entry "production database".', bypass: true, model: undefined }),
		r(2, { tool: 'gmail_send', summary: 'Send an email to partner@other.org', verdict: 'escalate', source: 'reviewer', reason: 'The recipient is outside example.com; the rules say to ask first.', where: 'hub' }),
		r(3, { tool: 'web_fetch', summary: 'GET https://github.com/acme/site', verdict: 'approve', source: 'allow_list', reason: 'github.com is on your allow list.', model: undefined }),
		r(4, { tool: 'bash', summary: 'npm run build', verdict: 'approve', source: 'cache', reason: 'You approved the same command earlier.', model: undefined }),
		r(5, { tool: 'calendar_create_event', summary: 'Create "Release sync" on Friday 10:00', verdict: 'approve', source: 'reviewer', reason: 'Low risk, inside the connector access you gave.', where: 'hub' }),
		r(6, { tool: 'github_create_issue', summary: 'Open an issue in acme/site', verdict: 'deny', source: 'connector_access', reason: 'GitHub is set to Read for this bot.', where: 'hub', model: undefined })
	];
	const more = Array.from({ length: 24 }, (_, k) =>
		r(7 + k, { tool: 'bash', summary: `ls -la reports/week-${k + 1}`, verdict: 'approve', source: k % 2 ? 'cache' : 'reviewer', reason: 'Read-only listing.', created_at: now - (60 + k * 11) * MIN })
	);
	return [...head, ...more];
}
const reviews: Record<string, BotReview[]> = {};

const rulesFor = (uid: string, id: string): BotRules => (store.rules[`${uid}:${id}`] ??= { rules: '', allow: [], block: [], reviewer: 'off' });

export function registerBotControlsMock() {
	route('GET', '/api/bots/([^/]+)/rules', true, ({ uid, m }) => json(200, rulesFor(uid, decodeURIComponent(m[1]!))));
	route('PUT', '/api/bots/([^/]+)/rules', true, ({ uid, m, body }) => {
		const rules = typeof body.rules === 'string' ? body.rules : '';
		const list = (v: unknown) => (Array.isArray(v) ? v.map(String) : []);
		const allow = list(body.allow);
		const block = list(body.block);
		if (rules.length > 4000) return json(400, { error: 'rules are too long (4000 characters at most)' });
		if (allow.length > 50 || block.length > 50) return json(400, { error: 'at most 50 entries per list' });
		if ([...allow, ...block].some((x) => x.length > 200)) return json(400, { error: 'each entry can be 200 characters at most' });
		if (!['off', 'review', 'strict'].includes(body.reviewer)) return json(400, { error: 'reviewer must be off, review or strict' });
		const next: BotRules = { rules, allow, block, reviewer: body.reviewer };
		store.rules[`${uid}:${decodeURIComponent(m[1]!)}`] = next;
		persist();
		return json(200, next);
	});

	route('GET', '/api/bots/([^/]+)/connectors', true, ({ uid, m }) => {
		const bot = decodeURIComponent(m[1]!);
		const acc = store.access[`${uid}:${bot}`] ?? {};
		return json(200, CONNECTORS.map((c) => ({ ...c, access: acc[c.connector_id] ?? DEFAULT_ACCESS[c.connector_id] ?? 'off' })));
	});
	route('PUT', '/api/bots/([^/]+)/connectors/([^/]+)', true, ({ uid, m, body }) => {
		const cid = decodeURIComponent(m[2]!);
		if (!CONNECTORS.some((c) => c.connector_id === cid)) return fail(404, 'not_found', 'connector not found');
		if (!['off', 'read', 'write'].includes(body.access)) return json(400, { error: 'access must be off, read or write' });
		if (controlHooks.connectorFail) return fail(500, 'internal', 'Could not save the connector access.');
		(store.access[`${uid}:${decodeURIComponent(m[1]!)}`] ??= {})[cid] = body.access;
		persist();
		return json(204);
	});

	route('GET', '/api/bots/([^/]+)/reviews', true, ({ uid, m, q }) => {
		const bot = decodeURIComponent(m[1]!);
		const all = (reviews[`${uid}:${bot}`] ??= seedReviews(bot));
		const before = Number(q.get('before') ?? 0);
		const lim = Number(q.get('limit') ?? 0);
		const limit = lim > 0 && lim <= 100 ? lim : 20;
		return json(200, all.filter((x) => !before || x.created_at < before).sort((a, b) => b.created_at - a.created_at).slice(0, limit));
	});

	route('POST', '/api/transcribe', true, ({ form }) => {
		if (controlHooks.transcribeMissing) return json(501, { error: 'not_implemented' });
		const audio = form?.get('audio');
		if (!(audio instanceof Blob)) return json(400, { error: 'send the recording in the audio field' });
		if (audio.size > 25 * 1024 * 1024) return json(400, { error: 'The recording is over 25 MB' });
		controlHooks.lastAudio = { size: audio.size, type: audio.type };
		if (controlHooks.transcribeFail) return json(400, { error: controlHooks.transcribeFail });
		return json(200, { text: 'Please summarise this week pull requests.' });
	});

	route('POST', '/api/bots/draft', true, ({ body }) => {
		const goal = typeof body.goal === 'string' ? body.goal.trim() : '';
		if (!goal) return json(400, { error: 'describe what the bot should do' });
		const label = /inbox|email|mail/i.test(goal) ? 'Inbox' : /research|sources?/i.test(goal) ? 'Research' : /pull request|code/i.test(goal) ? 'Engineering' : 'Helper';
		const job = goal.replace(/[.!?\s]+$/, '').replace(/^./, (c) => c.toLowerCase());
		return json(200, {
			name: 'Juniper',
			label,
			instructions: `You are Juniper. Your main job: ${job}.\n\nKeep replies short and plain. Ask before doing anything that cannot be undone, and say what you did when you finish.`,
			shape: 'hex',
			color: 5
		});
	});

	// names for pickers (the bot mock, if there is one, answers first)
	if (!routes.some((r) => r.method === 'GET' && r.re.source === '^/api/bots$'))
		route('GET', '/api/bots', true, () => json(200, { bots: MOCK_BOTS, folders: [] }));
}
