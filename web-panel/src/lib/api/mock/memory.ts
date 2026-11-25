// Mock (VITE_MOCK=1) for docs/autonomy-contract.md section 7.3 (user API) and the notes board:
// ~60 memories across 3 servers and 4 projects, 25 entities with edges between them, and a team
// notes board that any mission thread (or root task) gets on first read.
// Routes: GET /api/memory?q=&kind=&project=&server=&limit=&before=, DELETE /api/memory/{id} (204),
// GET /api/memory/entities?q=, GET /api/memory/graph?entity= (id or name), GET /api/notes/{board}, POST /api/notes/{board} (201 {id}).
import type { MemEdge, MemEntity, Memory, MemoryKind, Note } from '../types';

type Handler = (a: { uid: string; body: Record<string, any>; m: RegExpMatchArray; q: URLSearchParams }) => Promise<Response> | Response;
export interface MemoryMockCtx {
	route(method: string, path: string, h: Handler): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
}

const SERVERS = [
	{ id: 'mem-n1', name: 'atlas' },
	{ id: 'mem-n2', name: 'birch' },
	{ id: 'mem-n3', name: 'cedar' }
];
const PROJECTS = [
	{ id: 'mem-p1', name: 'Shop relaunch' },
	{ id: 'mem-p2', name: 'Docs site' },
	{ id: 'mem-p3', name: 'Data pipeline' },
	{ id: 'mem-p4', name: 'Growth' }
];

const ENTITIES: [string, string, string][] = [
	['Stripe', 'service', 'Payments provider for the shop; test keys live in the vault.'],
	['Postgres', 'service', 'Main database on atlas, version 16.'],
	['Checkout', 'feature', 'The cart to payment flow of the shop.'],
	['Coolify', 'service', 'Deploys the shop and the docs site.'],
	['Nightly import', 'job', 'Pulls supplier CSVs at 02:00 into Postgres.'],
	['Supplier CSV', 'file', 'Daily price and stock file from the main supplier.'],
	['Docs site', 'project', 'Public docs built with SvelteKit.'],
	['Shop relaunch', 'project', 'New storefront launching in December.'],
	['Maya', 'person', 'Owner; prefers short status updates.'],
	['Telegram', 'service', 'Where mission reports are sent.'],
	['Cloudflare', 'service', 'DNS and CDN for every site.'],
	['Redis', 'service', 'Session cache on birch.'],
	['Search', 'feature', 'Product search, backed by Meilisearch.'],
	['Meilisearch', 'service', 'Search engine on cedar.'],
	['Blog', 'feature', 'Growth blog on the docs site.'],
	['SEO audit', 'task', 'Quarterly SEO review of the blog.'],
	['Invoice PDFs', 'feature', 'Generated after each paid order.'],
	['Refund policy', 'document', '30 days, no questions asked.'],
	['GA4', 'service', 'Analytics for the shop and blog.'],
	['Backup', 'job', 'Nightly Postgres dump to object storage.'],
	['S3 bucket', 'service', 'Object storage for backups and images.'],
	['Image sizes', 'task', 'Resize product images to 3 widths.'],
	['Login', 'feature', 'Email and Google sign-in for the shop.'],
	['Rate limits', 'topic', 'API limits on the supplier and Stripe.'],
	['Release notes', 'document', 'Written for every shop release.']
];
// [src, dst, relation]
const EDGES: [number, number, string][] = [
	[2, 0, 'pays through'], [2, 22, 'needs'], [2, 16, 'creates'], [0, 23, 'has'], [0, 17, 'follows'],
	[1, 19, 'backed up by'], [19, 20, 'writes to'], [4, 5, 'reads'], [4, 1, 'writes to'], [4, 23, 'hits'],
	[7, 2, 'includes'], [7, 12, 'includes'], [7, 22, 'includes'], [7, 3, 'deployed by'], [6, 3, 'deployed by'],
	[6, 14, 'hosts'], [14, 15, 'reviewed by'], [14, 18, 'tracked in'], [12, 13, 'runs on'], [22, 11, 'stores sessions in'],
	[8, 9, 'gets reports on'], [8, 7, 'owns'], [10, 6, 'serves'], [10, 7, 'serves'], [21, 20, 'stored in'],
	[7, 24, 'documented in'], [7, 1, 'uses'], [2, 18, 'tracked in']
];

const TEXTS: [MemoryKind, string, number][] = [
	['decision', 'Checkout uses Stripe Payment Element instead of hosted Checkout pages.', 0],
	['fact', 'Stripe test mode webhook secret is stored in the vault as STRIPE_WHSEC.', 0],
	['result', 'Checkout end to end test passed on atlas: 14 orders, 0 failures.', 0],
	['preference', 'Maya wants a one line status in Telegram after every mission cycle.', 3],
	['fact', 'Postgres on atlas runs version 16 with 4 GB shared buffers.', 2],
	['result', 'Nightly import finished in 6 min, 12,400 rows from the Supplier CSV.', 2],
	['decision', 'Nightly import moves to 02:00 so it does not overlap the Backup job.', 2],
	['fact', 'Supplier CSV uses semicolons and comma decimals.', 2],
	['file', 'reports/import-2026-11-20.md: summary of last night’s Nightly import.', 2],
	['fact', 'Coolify redeploys the Shop relaunch on every push to main.', 0],
	['decision', 'Docs site deploys from the docs branch through Coolify, not GitHub Pages.', 1],
	['result', 'Docs site build time dropped from 3 min to 48 s after caching node_modules.', 1],
	['note', 'Cloudflare cache must be purged after each Docs site deploy.', 1],
	['fact', 'Redis on birch keeps Login sessions for 14 days.', 0],
	['decision', 'Search uses Meilisearch on cedar; Postgres full text was too slow on 50k products.', 0],
	['result', 'Meilisearch index rebuilt: 51,203 products in 41 s.', 0],
	['fact', 'Blog posts live under /blog on the Docs site.', 3],
	['result', 'SEO audit: 12 posts missing meta descriptions, 3 broken links.', 3],
	['note', 'SEO audit should run again in February.', 3],
	['fact', 'GA4 property for the shop is separate from the Blog property.', 3],
	['file', 'growth/seo-audit-q4.md: full list of SEO audit findings.', 3],
	['fact', 'Invoice PDFs are created by a worker on birch after Stripe confirms payment.', 0],
	['decision', 'Invoice PDFs keep the old numbering scheme for the tax office.', 0],
	['fact', 'Refund policy is 30 days; refunds go through Stripe, never manual bank transfer.', 0],
	['preference', 'Maya prefers British spelling in Release notes.', 0],
	['result', 'Release notes for 2.3 drafted and posted to the Shop relaunch chat.', 0],
	['fact', 'Backup writes a Postgres dump to the S3 bucket at 03:30 every night.', 2],
	['result', 'Backup restore test on cedar worked: 2.1 GB restored in 4 min.', 2],
	['decision', 'Keep 30 daily and 12 monthly Backup copies in the S3 bucket.', 2],
	['fact', 'Image sizes: product images are resized to 320, 768 and 1600 px wide.', 0],
	['result', 'Image sizes job converted 8,900 images to WebP, saving 61% space.', 0],
	['file', 'scripts/resize.sh: the script used for Image sizes.', 0],
	['fact', 'Login with Google is live; Apple sign-in was dropped.', 0],
	['decision', 'Login sends a magic link instead of passwords for new accounts.', 0],
	['fact', 'Rate limits: the supplier API allows 60 requests a minute.', 2],
	['fact', 'Rate limits: Stripe test mode allows 25 requests a second.', 0],
	['note', 'Back off for 2 s on a 429 from the supplier; it bans after 5 in a row.', 2],
	['fact', 'Telegram bot posts mission reports to the "Synus ops" group.', 3],
	['preference', 'No Telegram messages between 22:00 and 07:00 unless something is down.', 3],
	['fact', 'Cloudflare proxies the shop; the origin IP is atlas.', 0],
	['result', 'Cloudflare cache hit rate is 87% on the Docs site.', 1],
	['decision', 'Shop relaunch goes live on 2 December after the Checkout test passes twice.', 0],
	['note', 'Checkout still shows the old shipping table on mobile.', 0],
	['fact', 'The Docs site search uses the same Meilisearch instance with a separate index.', 1],
	['result', 'Docs site link check: 0 broken links across 214 pages.', 1],
	['fact', 'GA4 conversion event for Checkout is "purchase".', 0],
	['result', 'Checkout conversion was 2.8% last week in GA4.', 3],
	['decision', 'Growth focuses on the Blog until the Shop relaunch is live.', 3],
	['note', 'Write a post about the Refund policy for the Blog.', 3],
	['fact', 'Postgres connection limit is 100; the Nightly import uses 4.', 2],
	['result', 'Nightly import skipped 37 rows with empty prices from the Supplier CSV.', 2],
	['preference', 'Maya wants failed Nightly import runs reported, successful ones only in the digest.', 2],
	['fact', 'S3 bucket lifecycle moves objects older than 90 days to cold storage.', 2],
	['file', 'infra/backup.yaml: Backup schedule and retention.', 2],
	['fact', 'Redis on birch has 512 MB max memory with LRU eviction.', 0],
	['result', 'Login load test: 400 sign-ins a minute without errors.', 0],
	['note', 'Search should treat "tee" and "t-shirt" as the same word.', 0],
	['decision', 'Release notes go out on Thursdays.', 0],
	['fact', 'Coolify runs on atlas and also manages birch and cedar.', 1],
	['result', 'SEO audit fixes shipped: meta descriptions added to 12 Blog posts.', 3]
];

const NOTES: [string, string][] = [
	['main', 'Split the job: one helper on Checkout, one on Search, one on Release notes.'],
	['checkout-helper', 'Found it: the mobile shipping table is cached by Cloudflare. Purging fixes it.'],
	['search-helper', 'Meilisearch synonyms for "tee" and "t-shirt" added; reindex took 41 s.'],
	['checkout-helper', 'Stripe test payment passed twice on atlas. Checkout is ready.'],
	['notes-helper', 'Release notes 2.3 drafted; waiting on the Search change to list it.'],
	['main', 'All three done. Posting the summary to Telegram.']
];

interface UserState {
	memories: Memory[];
	entities: MemEntity[];
	edges: MemEdge[];
	notes: Record<string, Note[]>;
	seq: number;
}

function seed(): UserState {
	const now = Date.now();
	const entities: MemEntity[] = ENTITIES.map(([name, type, summary], i) => ({
		id: `ent-${i + 1}`,
		name,
		type,
		summary,
		aliases: [],
		updated_at: now - i * 3_600_000
	}));
	const memories: Memory[] = TEXTS.map(([kind, text, p], i) => {
		const s = SERVERS[i % 3];
		const proj = PROJECTS[p];
		return {
			id: `mem-${i + 1}`,
			text,
			kind,
			project_id: proj.id,
			project_name: proj.name,
			node_id: s.id,
			node_name: s.name,
			task_id: `mem-task-${(i % 17) + 1}`,
			tags: ENTITIES.filter(([n]) => text.includes(n)).map(([n]) => n.toLowerCase()),
			embedded: i % 6 !== 5,
			agent_id: i % 4 === 0 ? `helper-${i}` : null,
			// Phase 4: most memories are shared; some belong to one bot (ids match mock/botControls.ts)
			scope: i % 6 === 1 || i % 6 === 4 ? ('bot' as const) : ('shared' as const),
			bot_id: i % 6 === 1 ? 'bot-ana' : i % 6 === 4 ? 'bot-ron' : null,
			importance: (i % 5) + 1,
			source: kind === 'result' ? 'task summary' : 'agent',
			created_at: now - (i * 97 + (i % 7) * 13) * 60_000
		};
	});
	const memFor = (a: string, b: string) => memories.find((m) => m.text.includes(a) && m.text.includes(b))?.id ?? null;
	const edges: MemEdge[] = EDGES.map(([a, b, rel], i) => ({
		id: `edge-${i + 1}`,
		src: entities[a].id,
		dst: entities[b].id,
		rel,
		memory_id: memFor(entities[a].name, entities[b].name),
		created_at: now - i * 7_200_000,
		// one temporal fact that has stopped being true (Apple sign-in style): shown greyed in the graph
		valid_until: i === EDGES.length - 1 ? now - 86_400_000 : null
	}));
	return { memories, entities, edges, notes: {}, seq: 1000 };
}

const words = (s: string) => s.toLowerCase().split(/\s+/).filter(Boolean);
function matches(text: string, q: string): number {
	const t = text.toLowerCase();
	const ws = words(q);
	if (!ws.length) return 1;
	const hit = ws.filter((w) => t.includes(w)).length;
	return hit === ws.length ? hit / ws.length : 0;
}

export function registerMemoryMock({ route, json, fail }: MemoryMockCtx) {
	const users: Record<string, UserState> = {};
	const st = (uid: string) => (users[uid] ??= seed());

	route('GET', '/api/memory', ({ uid, q }) => {
		const s = st(uid);
		const query = q.get('q') ?? '';
		const kind = q.get('kind') ?? '';
		const project = q.get('project') ?? '';
		const server = q.get('server') ?? '';
		const before = Number(q.get('before') ?? 0);
		const bot = q.get('bot') ?? '';
		const scope = q.get('scope') ?? '';
		if (q.get('before') && !(before >= 0)) return fail(400, 'invalid_before', 'before must be a unix time in milliseconds');
		const lim = Number(q.get('limit') ?? 0);
		const limit = lim > 0 && lim <= 100 ? lim : 50;
		const list = s.memories
			.filter((m) => (!kind || kind.split(',').includes(m.kind)) && (!before || m.created_at < before) && (!project || m.project_id === project) && (!server || m.node_id === server) && (!bot || m.bot_id === bot) && (!scope || m.scope === scope))
			.map((m) => ({ ...m, score: matches(m.text, query) }))
			.filter((m) => m.score > 0)
			.sort((a, b) => (query ? b.score - a.score : 0) || b.created_at - a.created_at)
			.slice(0, limit)
			.map((m) => (query ? m : { ...m, score: undefined }));
		return json(200, { memories: list, partial: false });
	});

	route('DELETE', '/api/memory/([^/]+)', ({ uid, m }) => {
		const s = st(uid);
		const id = decodeURIComponent(m[1]);
		if (!s.memories.some((x) => x.id === id)) return fail(404, 'not_found', 'memory not found');
		s.memories = s.memories.filter((x) => x.id !== id);
		s.edges = s.edges.map((e) => (e.memory_id === id ? { ...e, memory_id: null } : e));
		return json(204);
	});

	route('GET', '/api/memory/entities', ({ uid, q }) => {
		const query = (q.get('q') ?? '').toLowerCase().trim();
		const s = st(uid);
		const list = s.entities.filter((e) => !query || e.name.toLowerCase().includes(query) || e.type.includes(query));
		return json(200, { entities: list });
	});

	route('GET', '/api/memory/graph', ({ uid, q }) => {
		const s = st(uid);
		const key = (q.get('entity') ?? '').toLowerCase();
		const e = s.entities.find((x) => x.id.toLowerCase() === key || x.name.toLowerCase() === key);
		if (!key) return fail(400, 'entity_required', 'entity is required');
		if (!e) return fail(404, 'not_found', 'entity not found');
		const edges = s.edges.filter((x) => x.src === e.id || x.dst === e.id);
		const ids = new Set(edges.flatMap((x) => [x.src, x.dst]));
		ids.delete(e.id);
		const linked = new Set(edges.map((x) => x.memory_id).filter(Boolean));
		const name = e.name.toLowerCase();
		const memories = s.memories.filter((m) => linked.has(m.id) || m.text.toLowerCase().includes(name));
		return json(200, { entity: e, entities: s.entities.filter((x) => ids.has(x.id)), edges, memories });
	});

	const board = (uid: string, id: string) => {
		const s = st(uid);
		if (!s.notes[id]) {
			const now = Date.now();
			s.notes[id] = NOTES.map(([author, text], i) => ({
				id: `note-${id}-${i + 1}`,
				board_id: id,
				author,
				text,
				created_at: now - (NOTES.length - i) * 4 * 60_000
			}));
		}
		return s.notes[id];
	};
	route('GET', '/api/notes/([^/]+)', ({ uid, m }) => {
		const id = decodeURIComponent(m[1]);
		return json(200, { board: id, notes: board(uid, id) });
	});
	route('POST', '/api/notes/([^/]+)', ({ uid, m, body }) => {
		const text = String(body?.text ?? '').trim();
		if (!text) return fail(400, 'invalid_note', 'note text is empty');
		const s = st(uid);
		const id = `note-${++s.seq}`;
		const b = decodeURIComponent(m[1]);
		board(uid, b).push({ id, board_id: b, author: 'you', text, created_at: Date.now() });
		return json(201, { id });
	});
}
