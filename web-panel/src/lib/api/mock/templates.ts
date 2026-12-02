// Mock (VITE_MOCK=1) of the bot template routes in docs/specs/BOT-TEMPLATES.md (synus.bot/v1):
//   GET  /api/templates/gallery                 built-in starters (bot-templates/*.json at the repo root)
//   POST /api/bots/{id}/template                export (422 secret_found, strips emails / phones)
//   GET  /api/templates, GET|DELETE /api/templates/{id}, POST|DELETE /api/templates/{id}/link
//   POST /api/templates/preview | install | propose
//   GET  /api/templates/packs, POST /api/templates/packs/preview | install   setup packs (bot-packs/*.json, synus.pack/v1)
//   POST /api/bot-folders/{id}/pack             export a folder as a pack
//   GET  /api/t/{link}                          PUBLIC (no session)
// Bots: the default bot is the agent profile (id "agent", see GET /api/agent); installed bots live here.
// State persists under its own localStorage key (synus.mock.templates), like the other self-contained mocks.
import type { CatalogEntry } from '../types';
import { S, json, fail, rid } from './state';
import { route } from './router';
import { addInstalledBot, ensureFolder } from './bots';

type Look = { shape: string; color: number };
interface Mem {
	kind: string;
	text: string;
}
interface Rout {
	name: string;
	prompt: string;
	cron: string;
	when: string;
	quiet: boolean;
}
export interface MockManifest {
	format: 'synus.bot/v1';
	slug?: string;
	name: string;
	label?: string;
	description?: string;
	category?: string;
	author?: string;
	look: Look;
	instructions: string;
	memories?: Mem[];
	skills?: string[];
	connectors?: string[];
	routines?: Rout[];
}
interface Finding {
	field: string;
	reason: string;
}
interface MockBot {
	id: string;
	user_id: string;
	name: string;
	label?: string;
	look: Look;
	instructions: string;
	memories: Mem[];
	routines: Rout[];
	skills: string[];
	connectors: string[];
	created_at: string;
}
interface Saved {
	id: string;
	user_id: string;
	bot_id: string;
	name: string;
	link_id: string | null;
	/** Team allow-list keyed by normalized email (mirrors the hub's template_shares) */
	shares?: { email: string; created_at: string }[];
	manifest: MockManifest;
	created_at: string;
	updated_at: string;
}
interface TplState {
	bots: MockBot[];
	saved: Saved[];
	/** edited instructions of the default bot (test hook), per user */
	agentInstructions: Record<string, string>;
}

const KEY = 'synus.mock.templates';
function load(): TplState {
	try {
		const raw = localStorage.getItem(KEY);
		if (raw) return { bots: [], saved: [], agentInstructions: {}, ...(JSON.parse(raw) as Partial<TplState>) };
	} catch {
		/* fall through */
	}
	return { bots: [], saved: [], agentInstructions: {} };
}
/** A template shared with uid: some share matches the account's email (never the owner). */
function mineShared(s: Saved, uid: string): boolean {
	const me = S.users.find((u) => u.id === uid)?.email.toLowerCase();
	return !!me && s.user_id !== uid && (s.shares ?? []).some((h) => h.email === me);
}

const T: TplState = load();
const save = () => {
	try {
		localStorage.setItem(KEY, JSON.stringify(T));
	} catch {
		/* private mode: keep in memory */
	}
};

// ---- gallery (the real files) and catalog. Globs, so a checkout without them still builds (0 templates). ----
const galleryFiles = import.meta.glob('../../../../../bot-templates/*.json', { eager: true, import: 'default' }) as Record<string, MockManifest>;
const GALLERY: MockManifest[] = Object.entries(galleryFiles)
	.sort(([a], [b]) => a.localeCompare(b))
	.map(([path, m]) => ({ ...m, slug: m.slug ?? path.replace(/^.*\//, '').replace(/\.json$/, '') }));
const catalogFiles = import.meta.glob('../../../../../connectors-catalog/catalog.json', { eager: true, import: 'default' }) as Record<
	string,
	{ connectors?: CatalogEntry[] }
>;
const CATALOG: CatalogEntry[] = Object.values(catalogFiles)[0]?.connectors ?? [];
// The mock cannot see the agent's skill folders: every skill counts as installed except names starting with "unknown-".
const skillKnown = (name: string) => !name.startsWith('unknown-');

// ---- scanning ----
const HARD: [RegExp, string][] = [
	[/\bsk-[A-Za-z0-9_-]{8,}/, 'looks like an API key (sk-...)'],
	[/\bghp_[A-Za-z0-9]{8,}/, 'looks like a GitHub token (ghp_...)'],
	[/\bAKIA[0-9A-Z]{8,}/, 'looks like an AWS access key (AKIA...)'],
	[/-----BEGIN/, 'contains a private key block'],
	[/\{\{\s*vault:/i, 'contains a vault reference ({{vault:...}})'],
	[/\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}/, 'looks like a JWT']
];
const PERSONAL: [RegExp, string][] = [
	[/[\w.+-]+@[\w-]+\.[\w.-]+/, 'contains an email address'],
	[/(?<!\d)\+?\d[\d\s().-]{8,}\d(?!\d)/, 'contains a phone number']
];
const hardReason = (text: string) => HARD.find(([re]) => re.test(text))?.[1];
const personalReason = (text: string) => PERSONAL.find(([re]) => re.test(text))?.[1];

// ---- normalise (import side) ----
const SHAPES = ['orb', 'square', 'blob', 'spark', 'diamond', 'hex', 'petal', 'ring'];
const CATEGORIES = ['General', 'Sales', 'Marketing', 'Support', 'Engineering', 'Ops', 'Personal'];
const KINDS = ['fact', 'decision', 'preference', 'note'];
const str = (v: unknown, max: number) => (typeof v === 'string' ? v.trim().slice(0, max) : '');

function normalise(raw: unknown): { manifest: MockManifest; stripped: Finding[] } | { error: Response } {
	const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, any>;
	if (o.format !== 'synus.bot/v1') return { error: fail(400, 'invalid_template', 'This is not a Synus bot template (format must be synus.bot/v1).') };
	if (JSON.stringify(o).length > 256 * 1024) return { error: fail(413, 'template_too_large', 'Templates can be at most 256 KB.') };
	const name = str(o.name, 40);
	if (!name) return { error: fail(400, 'invalid_template', 'A template needs a name (1 to 40 characters).') };
	const stripped: Finding[] = [];
	let instructions = str(o.instructions, 8000);
	if (!instructions) return { error: fail(400, 'invalid_template', 'A template needs instructions.') };
	const clean = (text: string, field: string) => {
		const r = hardReason(text);
		if (!r) return text;
		stripped.push({ field, reason: `${r}; removed` });
		return '[removed]';
	};
	instructions = clean(instructions, 'instructions');
	const memories: Mem[] = [];
	(Array.isArray(o.memories) ? o.memories : []).slice(0, 30).forEach((m: any, i: number) => {
		const text = str(m?.text, 500);
		if (!text) return;
		const r = hardReason(text) ?? personalReason(text);
		if (r) return void stripped.push({ field: `memories[${i}]`, reason: `${r}; removed` });
		memories.push({ kind: KINDS.includes(m?.kind) ? m.kind : 'note', text });
	});
	const routines: Rout[] = (Array.isArray(o.routines) ? o.routines : []).slice(0, 8).map((r: any, i: number) => ({
		name: str(r?.name, 60) || `Routine ${i + 1}`,
		prompt: clean(str(r?.prompt, 2000), `routines[${i}].prompt`),
		cron: str(r?.cron, 60) || '0 9 * * *',
		when: str(r?.when, 60) || 'On a schedule',
		quiet: !!r?.quiet
	}));
	const look: Look = {
		shape: SHAPES.includes(o.look?.shape) ? o.look.shape : 'orb',
		color: Number.isInteger(o.look?.color) && o.look.color >= 1 && o.look.color <= 10 ? o.look.color : 1
	};
	const strList = (v: unknown, n: number): string[] => (Array.isArray(v) ? v.filter((x) => typeof x === 'string' && x).slice(0, n) : []);
	const m: MockManifest = { format: 'synus.bot/v1', name, look, instructions };
	if (typeof o.slug === 'string' && /^[a-z0-9-]{1,48}$/.test(o.slug)) m.slug = o.slug;
	if (str(o.label, 24)) m.label = str(o.label, 24);
	if (str(o.description, 280)) m.description = str(o.description, 280);
	if (CATEGORIES.includes(o.category)) m.category = o.category;
	if (str(o.author, 60) && !/@/.test(o.author)) m.author = str(o.author, 60);
	m.memories = memories;
	m.skills = strList(o.skills, 20);
	m.connectors = strList(o.connectors, 12);
	m.routines = routines;
	return { manifest: m, stripped };
}

// ---- helpers ----
const catalogEntry = (id: string) => CATALOG.find((c) => c.id === id);
const connected = (uid: string, id: string) => S.connectors.some((c) => c.user_id === uid && c.catalog_id === id);
const originOf = () => (typeof location !== 'undefined' ? location.origin : '');
const linkId = () => Math.random().toString(36).slice(2, 10) + Math.random().toString(36).slice(2, 6);
const hash = (s: string) => [...s].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 7);
const now = () => new Date().toISOString();

const review = (uid: string, manifest: MockManifest, source: string, stripped: Finding[]) => ({
	manifest,
	source,
	connectors: (manifest.connectors ?? []).map((id) => {
		const e = catalogEntry(id);
		return { id, name: e?.name ?? id, connected: connected(uid, id), known: !!e };
	}),
	unknown_skills: (manifest.skills ?? []).filter((s) => !skillKnown(s)),
	stripped,
	warnings: [] as string[]
});

const visibilityOf = (s: Saved) => (s.link_id ? 'link' : (s.shares ?? []).length ? 'team' : 'private');
const savedView = (s: Saved) => ({
	visibility: visibilityOf(s),
	shared_with: s.shares ?? [],
	id: s.id,
	bot_id: s.bot_id,
	name: s.name,
	link_id: s.link_id,
	url: s.link_id ? `${originOf()}/t/${s.link_id}` : null,
	manifest: s.manifest,
	created_at: s.created_at,
	updated_at: s.updated_at
});
const botView = (b: MockBot) => ({
	id: b.id,
	name: b.name,
	...(b.label ? { label: b.label } : {}),
	look: b.look,
	instructions: b.instructions,
	created_at: b.created_at
});

/** The default bot is the agent profile; "default" is accepted as an alias. */
function getBot(uid: string, id: string): MockBot | undefined {
	if (id === 'agent' || id === 'default') {
		const a = S.agents[uid];
		const name = a?.name || 'Synus';
		const shape = SHAPES.includes(a?.avatar?.shape ?? '') ? (a!.avatar.shape as string) : 'orb';
		return {
			id: 'agent',
			user_id: uid,
			name,
			label: 'Assistant',
			look: { shape, color: (hash(a?.avatar?.color ?? name) % 10) + 1 },
			instructions:
				T.agentInstructions[uid] ??
				`You are ${name}, a calm general assistant. Answer plainly, ask one short question when something is unclear, and never act on someone else's behalf without asking first.`,
			memories: [
				{ kind: 'preference', text: 'Keep answers short and in plain words.' },
				{ kind: 'fact', text: 'Reach the owner at maya@example.com or +1 415 555 0134.' }
			],
			routines: [],
			skills: [],
			connectors: [],
			created_at: '2026-11-01T09:00:00.000Z'
		};
	}
	return T.bots.find((b) => b.id === id && b.user_id === uid);
}

function resolve(uid: string, body: Record<string, any>): { manifest: MockManifest; source: string; stripped: Finding[] } | { error: Response } {
	if (typeof body.slug === 'string') {
		const g = GALLERY.find((t) => t.slug === body.slug);
		if (!g) return { error: fail(404, 'template_not_found', 'That template is not in the gallery.') };
		const n = normalise(g);
		return 'error' in n ? n : { ...n, source: 'gallery' };
	}
	if (typeof body.shared_id === 'string') {
		const s = T.saved.find((x) => x.id === body.shared_id && mineShared(x, uid));
		if (!s) return { error: fail(404, 'not_found', 'shared template not found') };
		const n = normalise(s.manifest);
		return 'error' in n ? n : { ...n, source: 'team' };
	}
	if (typeof body.link_id === 'string') {
		const s = T.saved.find((x) => x.link_id === body.link_id);
		if (!s) return { error: fail(404, 'template_not_found', 'This template link is no longer available.') };
		const n = normalise(s.manifest);
		return 'error' in n ? n : { ...n, source: 'link' };
	}
	if (body.manifest) {
		const n = normalise(body.manifest);
		return 'error' in n ? n : { ...n, source: body.source === 'chat' ? 'chat' : 'file' };
	}
	return { error: fail(400, 'invalid_request', 'Send a slug, a link_id or a manifest.') };
}

// ---- propose (deterministic, no LLM) ----
const STOP = new Set(['the', 'and', 'for', 'that', 'with', 'from', 'into', 'this', 'what', 'when', 'your', 'my', 'about', 'each', 'every', 'bot', 'can', 'will', 'new', 'make', 'help', 'need', 'want']);
const words = (s: string) => (s.toLowerCase().match(/[a-z][a-z0-9]{2,}/g) ?? []).filter((w) => !STOP.has(w));

function routinesFor(when: string, name: string, job: string): Rout[] {
	const w = when.toLowerCase();
	const prompt = `Do your job: ${job}`.slice(0, 2000);
	if (/morning|daily|every day/.test(w)) return [{ name: `${name} (morning)`.slice(0, 60), prompt, cron: '0 8 * * *', when: 'Every day at 8:00', quiet: false }];
	if (/weekday/.test(w)) return [{ name: `${name} (weekdays)`.slice(0, 60), prompt, cron: '0 9 * * 1-5', when: 'Weekdays at 9:00', quiet: false }];
	if (/week/.test(w)) return [{ name: `${name} (weekly)`.slice(0, 60), prompt, cron: '0 9 * * 1', when: 'Mondays at 9:00', quiet: false }];
	return [];
}

function propose(body: Record<string, any>) {
	const job = str(body.job, 600);
	if (!job) return fail(400, 'invalid_request', 'Tell me what the bot should do.');
	const jw = new Set(words(job));
	let best: MockManifest | undefined;
	let top = 0;
	for (const t of GALLERY) {
		const tw = new Set(words(`${t.name} ${t.description ?? ''} ${t.category ?? ''} ${t.slug ?? ''}`));
		let score = 0;
		for (const w of jw) if (tw.has(w)) score++;
		if (score > top) {
			top = score;
			best = t;
		}
	}
	const when = str(body.when, 60);
	const title = job
		.split(/\s+/)
		.filter((w) => !STOP.has(w.toLowerCase().replace(/\W/g, '')))
		.slice(0, 3)
		.map((w) => w.charAt(0).toUpperCase() + w.slice(1))
		.join(' ');
	const name = str(body.name, 40) || title.slice(0, 40) || 'New bot';
	const apps: string[] = Array.isArray(body.apps) ? body.apps.filter((a: unknown) => typeof a === 'string' && a.trim()).map((a: string) => a.trim()) : [];
	const connectors: string[] = [];
	for (const a of apps) {
		const q = a.toLowerCase();
		const e =
			CATALOG.find((c) => c.id === q) ??
			CATALOG.find((c) => c.name.toLowerCase() === q) ??
			CATALOG.find((c) => c.name.toLowerCase().includes(q) || (c.aliases ?? []).some((x) => x.toLowerCase() === q));
		if (e && !connectors.includes(e.id)) connectors.push(e.id);
	}
	const lines = [`You are ${name}. Your job: ${job}`];
	if (when) lines.push(`You work: ${when.toLowerCase()}.`);
	if (apps.length) lines.push(`Apps you may use: ${apps.join(', ')}. Ask before changing anything in them.`);
	if (best) lines.push(`\nHow to work (from the "${best.name}" template):\n${best.instructions}`);
	const manifest: MockManifest = {
		format: 'synus.bot/v1',
		name,
		description: job.slice(0, 280),
		category: best?.category ?? 'General',
		look: best?.look ?? { shape: SHAPES[hash(name) % SHAPES.length]!, color: (hash(name) % 10) + 1 },
		instructions: lines.join('\n').slice(0, 8000),
		memories: [],
		skills: best?.skills ?? [],
		connectors,
		routines: routinesFor(when, name, job)
	};
	if (best?.label) manifest.label = best.label;
	return json(200, { manifest, ...(best?.slug ? { based_on: best.slug } : {}) });
}

// ---- setup packs (synus.pack/v1): bot-packs/*.json, review, install (folders + bots, routines OFF), folder export ----
interface MockPackBot {
	folder?: string;
	template?: string;
	bot?: MockManifest;
}
interface MockPack {
	format: 'synus.pack/v1';
	slug?: string;
	name: string;
	description?: string;
	author?: string;
	folders: { name: string }[];
	bots: MockPackBot[];
}
const packFiles = import.meta.glob('../../../../../bot-packs/*.json', { eager: true, import: 'default' }) as Record<string, MockPack>;
const PACKS: MockPack[] = Object.entries(packFiles)
	.sort(([a], [b]) => a.localeCompare(b))
	.map(([path, p]) => ({ ...p, slug: p.slug ?? path.replace(/^.*\//, '').replace(/\.json$/, '') }));
const packResolved = (p: MockPack): MockPack => ({
	...p,
	bots: p.bots.map((b) => (b.template ? { ...b, bot: GALLERY.find((g) => g.slug === b.template) } : b))
});
const slugOf = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 48) || 'pack';
/** test hook: the next pack install stops after this many bots (null = never) */
let failPackAfter: number | null = null;

function normalisePack(raw: unknown): { pack: MockPack } | { error: Response } {
	const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, any>;
	if (o.format !== 'synus.pack/v1') return { error: fail(400, 'invalid_template', 'This is not a Synus setup pack (format must be synus.pack/v1).') };
	if (JSON.stringify(o).length > 1024 * 1024) return { error: fail(413, 'too_large', 'A setup pack can be at most 1 MB.') };
	const name = str(o.name, 40);
	if (!name) return { error: fail(400, 'invalid_template', 'A pack needs a name (1 to 40 characters).') };
	const folders = (Array.isArray(o.folders) ? o.folders : []).slice(0, 8).map((f: any) => ({ name: str(f?.name, 40) })).filter((f) => f.name);
	const list = Array.isArray(o.bots) ? o.bots : [];
	if (!list.length || list.length > 12) return { error: fail(400, 'invalid_template', 'A pack needs 1 to 12 bots.') };
	const bots: MockPackBot[] = [];
	for (const [i, b] of list.entries()) {
		const folder = str(b?.folder, 40);
		const f = folder ? folders.find((x) => x.name.toLowerCase() === folder.toLowerCase()) : undefined;
		if (folder && !f) return { error: fail(400, 'invalid_template', `bots[${i}]: folder "${folder}" is not in the pack's folders.`) };
		const base = { ...(f ? { folder: f.name } : {}) };
		if (typeof b?.template === 'string' && b.template) {
			if (!GALLERY.some((g) => g.slug === b.template)) return { error: fail(400, 'invalid_template', `bots[${i}]: "${b.template}" is not a starter template on this hub.`) };
			bots.push({ ...base, template: b.template });
		} else {
			const n = normalise(b?.bot);
			if ('error' in n) return n;
			bots.push({ ...base, bot: n.manifest });
		}
	}
	const pack: MockPack = { format: 'synus.pack/v1', name, folders, bots };
	if (typeof o.slug === 'string' && /^[a-z0-9-]{1,48}$/.test(o.slug)) pack.slug = o.slug;
	if (str(o.description, 280)) pack.description = str(o.description, 280);
	if (str(o.author, 60) && !/@/.test(o.author)) pack.author = str(o.author, 60);
	return { pack };
}

function resolvePack(body: Record<string, any>): { pack: MockPack; source: string } | { error: Response } {
	const hasManifest = !!body.manifest && typeof body.manifest === 'object';
	if (!!body.slug === hasManifest) return { error: fail(400, 'invalid_request', 'Send exactly one of slug or manifest.') };
	if (body.slug) {
		const p = PACKS.find((x) => x.slug === body.slug);
		return p ? { pack: p, source: 'gallery' } : { error: fail(404, 'not_found', 'No such setup pack.') };
	}
	const n = normalisePack(body.manifest);
	return 'error' in n ? n : { pack: n.pack, source: 'file' };
}

function packReview(uid: string, p: MockPack, source: string) {
	const bots = packResolved(p).bots.map((b) => {
		const n = normalise(b.bot!);
		const m = 'error' in n ? (b.bot as MockManifest) : n.manifest;
		const stripped = 'error' in n ? [] : n.stripped;
		return { folder: b.folder ?? '', ...(b.template ? { template: b.template } : {}), ...review(uid, m, source, stripped) };
	});
	const seen = new Set<string>();
	const connectors = bots.flatMap((b) => b.connectors).filter((c) => !seen.has(c.id) && !!seen.add(c.id));
	return {
		pack: { ...p, bots: bots.map((b, i) => ({ ...p.bots[i], bot: b.manifest })) },
		source,
		folders: p.folders.map((f) => ({ name: f.name, exists: S.botFolders.some((x) => x.user_id === uid && x.name.toLowerCase() === f.name.toLowerCase()) })),
		bots,
		connectors,
		routines: bots.reduce((n, b) => n + (b.manifest.routines ?? []).length, 0),
		stripped: bots.flatMap((b) => b.stripped),
		warnings: bots.some((b) => (b.manifest.routines ?? []).length) ? ['Routines are added switched off. Turn them on when you are ready.'] : []
	};
}

function installPack(uid: string, p: MockPack, source: string) {
	const rv = packReview(uid, p, source);
	const folders = p.folders.map((f) => {
		const r = ensureFolder(uid, f.name);
		return { id: r.folder.id, name: f.name, created: r.created };
	});
	const out: Record<string, any>[] = [];
	const missing = new Map<string, { id: string; name: string }>();
	const result = () => ({
		pack: rv.pack,
		folders,
		bots: out,
		missing_connectors: [...missing.values()],
		warnings: rv.warnings
	});
	for (const [i, b] of rv.bots.entries()) {
		if (failPackAfter !== null && i >= failPackAfter) {
			failPackAfter = null;
			return fail(500, 'pack_install_failed', `The pack was only partly added. ${b.manifest.name} and the bots after it were not created. Nothing was switched on.`, {
				failed_bot: b.manifest.name,
				failed_index: i,
				created: result()
			});
		}
		const folderId = folders.find((f) => f.name === b.folder)?.id;
		const m = b.manifest;
		const bot = addInstalledBot(uid, {
			name: m.name,
			label: m.label,
			instructions: m.instructions,
			avatar: { shape: m.look.shape as any, color: m.look.color },
			folder_id: folderId
		});
		const missingHere = b.connectors.filter((c) => !c.connected).map((c) => ({ id: c.id, name: c.name }));
		for (const c of missingHere) missing.set(c.id, c);
		out.push({
			folder: b.folder,
			folder_id: folderId ?? '',
			bot: botView({ id: bot.id, user_id: uid, name: bot.name, label: bot.label, look: m.look, instructions: bot.instructions, memories: [], routines: [], skills: [], connectors: [], created_at: now() }),
			install_id: rid('ins'),
			memories_added: (m.memories ?? []).length,
			routines: (m.routines ?? []).map((x) => ({ name: x.name, cron: x.cron, when: x.when, enabled: false, created: true })),
			missing_connectors: missingHere
		});
	}
	failPackAfter = null;
	return json(201, result());
}

// ---- test hooks (window.__synusMock.templates) ----
export const templateHooks = {
	/** the next pack install creates this many bots, then fails (tests the partial-install message) */
	failPackAfter(n: number | null) {
		failPackAfter = n;
	},
	packCount: () => PACKS.length,
	/** replace the default bot's instructions for every user (e.g. with a fake key to test the export refusal) */
	setAgentInstructions(text: string) {
		for (const u of S.users) T.agentInstructions[u.id] = text;
		save();
	},
	galleryCount: () => GALLERY.length
};

export function registerTemplateRoutes() {
	route('GET', '/api/templates/gallery', true, () => json(200, { templates: GALLERY }));
	// setup packs (before the /api/templates/{id} routes below)
	route('GET', '/api/templates/packs', true, () => json(200, { packs: PACKS.map(packResolved) }));
	route('POST', '/api/templates/packs/preview', true, ({ uid, body }) => {
		const r = resolvePack(body);
		return 'error' in r ? r.error : json(200, packReview(uid, r.pack, r.source));
	});
	route('POST', '/api/templates/packs/install', true, ({ uid, body }) => {
		const r = resolvePack(body);
		return 'error' in r ? r.error : installPack(uid, r.pack, r.source);
	});
	route('POST', '/api/bot-folders/([^/]+)/pack', true, ({ uid, m }) => {
		const f = S.botFolders.find((x) => x.user_id === uid && x.id === decodeURIComponent(m[1]!));
		if (!f) return fail(404, 'not_found', 'Folder not found.');
		const inFolder = S.bots.filter((b) => b.user_id === uid && b.folder_id === f.id && !b.archived_at);
		if (!inFolder.length) return fail(400, 'invalid_template', 'The folder has no bots to export.');
		const findings: Finding[] = [];
		for (const b of inFolder) {
			const r = hardReason(b.instructions);
			if (r) findings.push({ field: `${b.name}: instructions`, reason: r });
		}
		if (findings.length) return fail(422, 'secret_found', 'This bot has something that looks like a secret. Remove it from the bot, then share again.', { findings });
		const pack: MockPack = {
			format: 'synus.pack/v1',
			slug: slugOf(f.name),
			name: f.name,
			folders: [{ name: f.name }],
			bots: inFolder.slice(0, 12).map((b) => ({
				folder: f.name,
				bot: {
					format: 'synus.bot/v1',
					name: b.name,
					...(b.label ? { label: b.label } : {}),
					look: { shape: b.avatar.shape, color: b.avatar.color },
					instructions: b.instructions || `You are ${b.name}.`,
					memories: [],
					skills: [],
					connectors: [],
					routines: []
				}
			}))
		};
		return json(200, { pack, stripped: [] });
	});
	route('POST', '/api/templates/preview', true, ({ uid, body }) => {
		const r = resolve(uid, body);
		return 'error' in r ? r.error : json(200, review(uid, r.manifest, r.source, r.stripped));
	});
	route('POST', '/api/templates/install', true, ({ uid, body }) => {
		const r = resolve(uid, body);
		if ('error' in r) return r.error;
		const m = r.manifest;
		const name = str(body.name, 40) || m.name;
		const bot: MockBot = {
			id: rid('bot'),
			user_id: uid,
			name,
			...(m.label ? { label: m.label } : {}),
			look: m.look,
			instructions: m.instructions,
			memories: m.memories ?? [],
			routines: m.routines ?? [],
			skills: m.skills ?? [],
			connectors: m.connectors ?? [],
			created_at: now()
		};
		T.bots.push(bot);
		save();
		const rv = review(uid, m, r.source, r.stripped);
		return json(201, {
			...rv,
			bot: botView(bot),
			install_id: rid('ins'),
			memories_added: bot.memories.length,
			routines: bot.routines.map((x) => ({ name: x.name, cron: x.cron, when: x.when, enabled: false, created: true })),
			missing_connectors: rv.connectors.filter((c) => !c.connected).map((c) => ({ id: c.id, name: c.name }))
		});
	});
	route('POST', '/api/templates/propose', true, ({ body }) => propose(body));

	route('POST', '/api/bots/([^/]+)/template', true, ({ uid, m, body }) => {
		const bot = getBot(uid, decodeURIComponent(m[1]!));
		if (!bot) return fail(404, 'not_found', 'No such bot.');
		const findings: Finding[] = [];
		const stripped: Finding[] = [];
		const scanHard = (text: string, field: string) => {
			const r = hardReason(text);
			if (r) findings.push({ field, reason: r });
		};
		scanHard(bot.instructions, 'instructions');
		const memories: Mem[] = [];
		bot.memories.forEach((mem, i) => {
			const hard = hardReason(mem.text);
			if (hard) return void findings.push({ field: `memories[${i}]`, reason: hard });
			const p = personalReason(mem.text);
			if (p) return void stripped.push({ field: `memories[${i}]`, reason: `${p}; left out` });
			memories.push(mem);
		});
		const routines = body.routines === false ? [] : bot.routines;
		routines.forEach((r, i) => scanHard(r.prompt, `routines[${i}].prompt`));
		if (findings.length)
			return fail(422, 'secret_found', 'This bot contains something that looks like a secret. Remove it and try again.', { findings });
		const owner = S.users.find((u) => u.id === uid)?.name ?? '';
		const manifest: MockManifest = {
			format: 'synus.bot/v1',
			name: bot.name,
			look: bot.look,
			instructions: bot.instructions,
			memories,
			skills: Array.isArray(body.skills) ? body.skills.slice(0, 20) : bot.skills,
			connectors: Array.isArray(body.connectors) ? body.connectors.slice(0, 12) : bot.connectors,
			routines
		};
		if (bot.label) manifest.label = bot.label;
		if (str(body.description, 280)) manifest.description = str(body.description, 280);
		if (CATEGORIES.includes(body.category)) manifest.category = body.category;
		if (owner && !/@/.test(owner)) manifest.author = owner.slice(0, 60);
		let s = T.saved.find((x) => x.user_id === uid && x.bot_id === bot.id);
		if (s) {
			s.manifest = manifest;
			s.name = bot.name;
			s.updated_at = now();
		} else {
			s = { id: rid('tpl'), user_id: uid, bot_id: bot.id, name: bot.name, link_id: null, manifest, created_at: now(), updated_at: now() };
			T.saved.push(s);
		}
		save();
		return json(201, { template: savedView(s), stripped });
	});

	route('GET', '/api/templates', true, ({ uid }) => json(200, { templates: T.saved.filter((s) => s.user_id === uid).map(savedView) }));
	const own = (uid: string, id: string) => T.saved.find((s) => s.id === decodeURIComponent(id) && s.user_id === uid);
	route('GET', '/api/templates/shared', true, ({ uid }) =>
		json(200, {
			templates: T.saved
				.filter((s) => mineShared(s, uid))
				.map((s) => ({
					id: s.id,
					name: s.name,
					owner_name: S.users.find((u) => u.id === s.user_id)?.name ?? '',
					manifest: s.manifest,
					updated_at: s.updated_at
				}))
		})
	);
	// Shares are keyed by the typed email; unknown/own/repeated emails look identical (no account oracle).
	const addShare = (_uid: string, s: Saved, email: unknown): Response | null => {
		const e = typeof email === 'string' ? email.trim().toLowerCase() : '';
		if (!e.includes('@') || e.length > 254) return fail(400, 'invalid_email', 'enter a full account email address');
		s.shares ??= [];
		if (s.shares.some((h) => h.email === e)) return null;
		if (s.shares.length >= 25) return fail(409, 'too_many_shares', 'a template can be shared with at most 25 people');
		s.shares.push({ email: e, created_at: now() });
		return null;
	};
	route('PUT', '/api/templates/([^/]+)/visibility', true, ({ uid, m, body }) => {
		const s = own(uid, m[1]!);
		if (!s) return fail(404, 'not_found', 'No such template.');
		const v = body?.visibility;
		if (v !== 'private' && v !== 'team' && v !== 'link') return fail(400, 'invalid_request', 'visibility must be private, team or link');
		if (v === 'team') {
			// SET the list: build it on a scratch copy so a bad email changes nothing.
			const next = { ...s, shares: [] as { email: string; created_at: string }[] } as Saved;
			for (const e of Array.isArray(body.emails) ? body.emails : []) {
				const err = addShare(uid, next, e);
				if (err) return err;
			}
			s.shares = (next.shares ?? []).map((n) => (s.shares ?? []).find((o) => o.email === n.email) ?? n);
			if (!(s.shares ?? []).length) return fail(400, 'invalid_request', 'add at least one account email to share with');
			s.link_id = null;
		} else {
			s.shares = [];
			s.link_id = v === 'link' ? (s.link_id ?? linkId()) : null;
		}
		save();
		return json(200, { template: savedView(s) });
	});
	route('POST', '/api/templates/([^/]+)/shares', true, ({ uid, m, body }) => {
		const s = own(uid, m[1]!);
		if (!s) return fail(404, 'not_found', 'No such template.');
		const err = addShare(uid, s, body?.email);
		if (err) return err;
		save();
		return json(200, { template: savedView(s) });
	});
	route('DELETE', '/api/templates/([^/]+)/shares/([^/]+)', true, ({ uid, m }) => {
		const s = own(uid, m[1]!);
		const target = decodeURIComponent(m[2]!);
		if (!s || !(s.shares ?? []).some((h) => h.email === target.toLowerCase())) return fail(404, 'not_found', 'share not found');
		s.shares = (s.shares ?? []).filter((h) => h.email !== target.toLowerCase());
		save();
		return json(200, { template: savedView(s) });
	});
	route('GET', '/api/templates/([^/]+)', true, ({ uid, m }) => {
		const s = own(uid, m[1]!);
		return s ? json(200, savedView(s)) : fail(404, 'not_found', 'No such template.');
	});
	route('DELETE', '/api/templates/([^/]+)', true, ({ uid, m }) => {
		const s = own(uid, m[1]!);
		if (!s) return fail(404, 'not_found', 'No such template.');
		T.saved = T.saved.filter((x) => x !== s);
		save();
		return json(204);
	});
	route('POST', '/api/templates/([^/]+)/link', true, ({ uid, m }) => {
		const s = own(uid, m[1]!);
		if (!s) return fail(404, 'not_found', 'No such template.');
		s.link_id ??= linkId();
		save();
		return json(200, { link_id: s.link_id, url: `${originOf()}/t/${s.link_id}` });
	});
	route('DELETE', '/api/templates/([^/]+)/link', true, ({ uid, m }) => {
		const s = own(uid, m[1]!);
		if (!s) return fail(404, 'not_found', 'No such template.');
		s.link_id = null;
		save();
		return json(204);
	});

	// public: anyone with the link, no session
	route('GET', '/api/t/([^/]+)', false, ({ m }) => {
		const s = T.saved.find((x) => x.link_id === decodeURIComponent(m[1]!));
		return s ? json(200, { manifest: s.manifest, updated_at: s.updated_at }) : fail(404, 'not_found', 'This template link is no longer available.');
	});
}
