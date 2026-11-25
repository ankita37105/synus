// Local types and pure helpers for the template components (design system v2, Phase 0).
// BotTemplate comes from $lib/bots/types; the review needs more than the card, so it is extended here.
import type { BotLook, BotTemplate } from '$lib/bots/types';
import type { Manifest, Pack, PackReview, Review } from '$lib/api/templates';

export interface TemplateConnection {
	name: string;
	/** true when the user already has this connector set up */
	connected: boolean;
}

export interface TemplateRoutinePreview {
	name: string;
	/** human schedule, e.g. "Weekdays at 9:00 AM" */
	schedule: string;
}

/** What the install review shows. Everything in here comes from the template author: untrusted text. */
export interface TemplateDetail extends BotTemplate {
	instructions: string;
	memories: string[];
	routineList: TemplateRoutinePreview[];
	connections: TemplateConnection[];
	/** ISO time */
	updatedAt?: string;
}

export const TEMPLATE_CATEGORIES = [
	'All',
	'General',
	'Sales',
	'Marketing',
	'Support',
	'Engineering',
	'Ops',
	'Personal'
] as const;

/** Category '' or 'All' means every template. Search matches name, description, author, category, connectors. */
export function filterTemplates<T extends BotTemplate>(list: T[], query: string, category: string): T[] {
	const q = query.trim().toLowerCase();
	const cat = category.trim().toLowerCase();
	return list.filter((t) => {
		if (cat && cat !== 'all' && (t.category ?? '').toLowerCase() !== cat) return false;
		if (!q) return true;
		return [t.name, t.description, t.author ?? '', t.category ?? '', ...(t.connectors ?? [])].some((s) =>
			s.toLowerCase().includes(q)
		);
	});
}

/** First `max` connectors plus how many are left over. */
export function splitConnectors(list: string[] | undefined, max = 3): { shown: string[]; more: number } {
	const all = list ?? [];
	return { shown: all.slice(0, max), more: Math.max(0, all.length - max) };
}

export function plural(n: number, one: string, many: string): string {
	return `${n} ${n === 1 ? one : many}`;
}

/** The one-line "what gets shared" summary on the share card. */
export function shareSummary(memories: number, connectors: number): string {
	const kept =
		memories === 0 && connectors === 0
			? 'Keeping only the instructions'
			: `Keeping ${[
					memories ? plural(memories, 'memory', 'memories') : '',
					connectors ? plural(connectors, 'connector', 'connectors') : ''
				]
					.filter(Boolean)
					.join(' and ')}`;
	return `${kept}; leaving out personal memories, secrets and chat history.`;
}

// ---- live data: manifest -> card / review shapes, share-link parsing ----

/** "google-calendar-mcp" -> "Google Calendar": fallback name for a connector id the catalog did not name. */
export function prettyConnector(id: string): string {
	const words = id
		.replace(/-(mcp|local|key|token|oauth)$/g, '')
		.split(/[-_]+/)
		.filter(Boolean);
	return words.map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(' ') || id;
}

export function slugify(name: string): string {
	return (
		name
			.toLowerCase()
			.replace(/[^a-z0-9]+/g, '-')
			.replace(/^-+|-+$/g, '')
			.slice(0, 48) || 'bot'
	);
}

/** Card shape for a manifest. `names` maps connector ids to catalog names (optional). */
export function manifestToTemplate(m: Manifest, names: Record<string, string> = {}): BotTemplate {
	const t: BotTemplate = {
		id: m.slug ?? slugify(m.name),
		name: m.name,
		description: m.description ?? '',
		look: m.look,
		connectors: (m.connectors ?? []).map((id) => names[id] ?? prettyConnector(id)),
		routines: (m.routines ?? []).length
	};
	if (m.category) t.category = m.category;
	if (m.author) t.author = m.author;
	return t;
}

/** Review shape (TemplateReview) from the hub's Review. All text stays untrusted plain text. */
export function reviewToDetail(r: Review, updatedAt?: string): TemplateDetail {
	const m = r.manifest;
	const base = manifestToTemplate(m);
	const detail: TemplateDetail = {
		...base,
		connectors: r.connectors.map((c) => c.name),
		instructions: m.instructions,
		memories: (m.memories ?? []).map((x) => x.text),
		routineList: (m.routines ?? []).map((x) => ({ name: x.name, schedule: x.when })),
		connections: r.connectors.map((c) => ({ name: c.name, connected: c.connected }))
	};
	if (updatedAt) detail.updatedAt = updatedAt;
	return detail;
}

const LINK_ID = /^[A-Za-z0-9_-]{6,64}$/;

/** Accepts `https://host/t/{id}`, `/t/{id}`, `t/{id}?x` or a bare id. Returns the link id or null. */
export function parseLinkInput(input: string): string | null {
	const s = input.trim();
	if (!s) return null;
	const m = /\/t\/([A-Za-z0-9_-]+)/.exec(s) ?? /^t\/([A-Za-z0-9_-]+)/.exec(s);
	const id = m ? m[1]! : s;
	return LINK_ID.test(id) ? id : null;
}

/** Same name a connector gets in review rows, for a "Connect" button label. */
export function missingLabel(list: { name: string }[]): string {
	return list.map((x) => x.name).join(', ');
}

/** Parse a template file's text. Returns the manifest or a message for the user. */
export function parseTemplateFile(text: string): { manifest: Manifest } | { error: string } {
	if (text.length > 256 * 1024) return { error: 'That file is larger than 256 KB, too big for a template.' };
	let data: unknown;
	try {
		data = JSON.parse(text);
	} catch {
		return { error: 'That file is not valid JSON.' };
	}
	const o = data as { manifest?: unknown; template?: { manifest?: unknown } } | null;
	const wrapped = o && typeof o === 'object' ? (o.manifest ?? o.template?.manifest ?? o.template) : undefined;
	const inner = wrapped ?? data;
	const m = inner as Partial<Manifest> | null;
	if (!m || typeof m !== 'object' || m.format !== 'synus.bot/v1')
		return { error: 'This is not a Synus bot template (format must be synus.bot/v1).' };
	return { manifest: m as Manifest };
}

/** Notes under the review header: what the scanner removed, skills this hub does not have, hub warnings. */
export function reviewNotes(r: Review): string[] {
	const out: string[] = [];
	for (const f of r.stripped) out.push(`Removed ${f.field}: ${f.reason}`);
	if (r.unknown_skills.length) out.push(`Skills not installed here: ${r.unknown_skills.join(', ')}. The bot works without them.`);
	const unknown = r.connectors.filter((c) => !c.known).map((c) => c.id);
	if (unknown.length) out.push(`Connectors this Synus does not know: ${unknown.join(', ')}.`);
	return [...out, ...r.warnings];
}

// ---- setup packs (synus.pack/v1) ----

/** Card shape for a gallery pack. All text stays untrusted plain text. */
export interface PackCardData {
	id: string;
	name: string;
	description: string;
	author?: string;
	folders: string[];
	bots: { name: string; look: BotLook }[];
	routines: number;
}

export function packToCard(p: Pack): PackCardData {
	const bots = p.bots.map((b) => b.bot).filter((m): m is Manifest => !!m);
	const card: PackCardData = {
		id: p.slug ?? slugify(p.name),
		name: p.name,
		description: p.description ?? '',
		folders: p.folders.map((f) => f.name),
		bots: bots.map((m) => ({ name: m.name, look: m.look })),
		routines: bots.reduce((n, m) => n + (m.routines ?? []).length, 0)
	};
	if (p.author) card.author = p.author;
	return card;
}

/** Search matches the pack name, description, folder names and bot names. */
export function filterPacks(list: PackCardData[], query: string): PackCardData[] {
	const q = query.trim().toLowerCase();
	if (!q) return list;
	return list.filter((p) =>
		[p.name, p.description, ...p.folders, ...p.bots.map((b) => b.name)].some((s) => s.toLowerCase().includes(q))
	);
}

/** What a pack file or a single template file holds, or a message for the user. */
export type ParsedFile = { kind: 'bot'; manifest: Manifest } | { kind: 'pack'; pack: Pack } | { error: string };

export function parseTemplateOrPackFile(text: string): ParsedFile {
	if (text.length > 1024 * 1024) return { error: 'That file is larger than 1 MB, too big for a template or pack.' };
	let data: unknown;
	try {
		data = JSON.parse(text);
	} catch {
		return { error: 'That file is not valid JSON.' };
	}
	const o = data as { format?: unknown; pack?: unknown } | null;
	const inner = (o && typeof o === 'object' && o.format === undefined && o.pack ? o.pack : data) as Partial<Pack> | null;
	if (inner && typeof inner === 'object' && inner.format === 'synus.pack/v1') {
		if (!Array.isArray(inner.bots) || inner.bots.length === 0) return { error: 'This pack has no bots in it.' };
		return { kind: 'pack', pack: inner as Pack };
	}
	if (text.length > 256 * 1024) return { error: 'That file is larger than 256 KB, too big for a template.' };
	const r = parseTemplateFile(text);
	return 'error' in r ? { error: 'This is not a Synus bot template or setup pack (format must be synus.bot/v1 or synus.pack/v1).' } : { kind: 'bot', manifest: r.manifest };
}

/** Notes under the pack review header: what the scanner removed, unknown connectors, hub warnings. */
export function packReviewNotes(r: PackReview): string[] {
	const out: string[] = [];
	for (const f of r.stripped) out.push(`Removed ${f.field}: ${f.reason}`);
	const unknown = r.connectors.filter((c) => !c.known).map((c) => c.id);
	if (unknown.length) out.push(`Connectors this Synus does not know: ${unknown.join(', ')}.`);
	const skills = [...new Set(r.bots.flatMap((b) => b.unknown_skills))];
	if (skills.length) out.push(`Skills not installed here: ${skills.join(', ')}. The bots work without them.`);
	return [...out, ...r.warnings];
}
