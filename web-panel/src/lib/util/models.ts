// Helpers for the composer's model picker: search, grouping by key and the "recently used" list.
// Only ids and model names are stored (never a key value).
import type { HubModel, ModelMeta, Secret, SynusNode } from '$lib/api/types';
import { PROVIDER_LABELS, providerLabel } from '$lib/api/pools';
import { familyOf, providerOf, type KeyLike } from './providers';

export const RECENT_KEY = 'synus.recentModels';
export const RECENT_MAX = 5;

export interface ModelGroup {
	id: string;
	label: string;
	provider: string;
	models: HubModel[];
}

/** a stable identity for a model of a key */
export const modelId = (m: Pick<HubModel, 'secret_id' | 'model'>) => `${m.secret_id}::${m.model}`;

/**
 * Case-insensitive match on the model id, its readable name and maker, and the key (label, provider
 * kind, real provider and host); every word of the query must match. Pass the secrets so a key's base
 * URL counts too ("apiclaw").
 */
export function filterModels(models: HubModel[], query: string, secrets: Secret[] = []): HubModel[] {
	const words = query.toLowerCase().split(/\s+/).filter(Boolean);
	if (!words.length) return models;
	return models.filter((m) => {
		const fam = familyOf(m.model);
		const prov = providerOf(keyOf(m, secrets));
		const hay = `${m.model} ${fam.pretty} ${fam.vendor} ${m.provider} ${m.label} ${prov.name} ${prov.host ?? ''}`.toLowerCase();
		return words.every((w) => hay.includes(w));
	});
}

/** what providerOf needs for a model's key: its label, provider kind and base URL (from the secret) */
export function keyOf(m: Pick<HubModel, 'secret_id' | 'label' | 'provider'>, secrets: Secret[] = []): KeyLike {
	const sec = secrets.find((s) => s.id === m.secret_id);
	const meta = sec?.kind === 'model' ? (sec.meta as ModelMeta) : undefined;
	return { label: m.label || sec?.label, provider: String(m.provider || meta?.provider || ''), base_url: meta?.base_url };
}

const isPool = (m: Pick<HubModel, 'pool' | 'storage'>) => !!m.pool || m.storage === 'pool';
const same = (a: string, b: string) => a.toLowerCase().replace(/[^a-z0-9]+/g, '') === b.toLowerCase().replace(/[^a-z0-9]+/g, '');

export interface KeySection {
	/** "pools", or "k:<secret id>" */
	id: string;
	/** "APIClaw", "OpenRouter", "Your server key · Fast VPS"; never "Custom (OpenAI-compatible)" */
	title: string;
	/** quiet text after the title: the key's own label, or which server holds it */
	note: string;
	/** the real provider's name ("" when unknown), to hide a vendor tag that only repeats it */
	provider: string;
	models: HubModel[];
}

/** where a server-locked key lives ("Fast VPS", "Fast VPS +1") */
function serverNames(sec: Secret | undefined, nodes: Pick<SynusNode, 'id' | 'name'>[]): string {
	const names = (sec?.nodes ?? []).map((id) => nodes.find((n) => n.id === id)?.name).filter((n): n is string => !!n);
	if (!names.length) return '';
	return names.length > 1 ? `${names[0]} +${names.length - 1}` : names[0];
}

/**
 * The picker's groups: load-balanced pools first, then one group per key (in the order given), titled
 * with the real provider of the key. Duplicates (the same key and model listed twice) are dropped.
 */
export function groupByKey(models: HubModel[], secrets: Secret[] = [], nodes: Pick<SynusNode, 'id' | 'name'>[] = []): KeySection[] {
	const seen = new Set<string>();
	const pools: HubModel[] = [];
	const by = new Map<string, KeySection>();
	for (const m of models) {
		const id = modelId(m);
		if (seen.has(id)) continue;
		seen.add(id);
		if (isPool(m)) {
			pools.push(m);
			continue;
		}
		let g = by.get(m.secret_id);
		if (!g) {
			const sec = secrets.find((s) => s.id === m.secret_id);
			const name = providerOf(keyOf(m, secrets)).name;
			const label = (m.label || sec?.label || '').trim();
			let title: string;
			let note = '';
			if (m.storage === 'node') {
				const where = ['Your server key', serverNames(sec, nodes)].filter(Boolean).join(' · ');
				title = name || where;
				note = name ? where : '';
			} else {
				title = name || label || 'Your key';
				note = name && label && !same(label, name) && !/compatible|^\s*custom\b/i.test(label) ? label : '';
			}
			g = { id: `k:${m.secret_id}`, title, note, provider: name, models: [] };
			by.set(m.secret_id, g);
		}
		g.models.push(m);
	}
	const out: KeySection[] = pools.length ? [{ id: 'pools', title: 'Load-balanced', note: '', provider: '', models: pools }] : [];
	return [...out, ...by.values()];
}

export interface ModelRow {
	/** "Qwen 3.8 Max"; a pool keeps its alias */
	name: string;
	/** who made it ("Qwen"), "" when unknown or when it only repeats the provider */
	vendor: string;
	/** the raw id ("apiclaw/qwen3.8-max-0902"), "" when it says nothing more than the name */
	id: string;
}

/** What a picker row shows. `provider` is the group's provider name, to drop a vendor tag that repeats it. */
export function modelRow(m: Pick<HubModel, 'model' | 'label' | 'pool' | 'storage'>, provider = ''): ModelRow {
	if (isPool(m)) return { name: m.model || m.label, vendor: '', id: '' };
	const fam = familyOf(m.model);
	const name = fam.pretty || m.label;
	const vendor = fam.vendor && !(provider && provider.toLowerCase().includes(fam.vendor.toLowerCase())) ? fam.vendor : '';
	return { name, vendor, id: m.model && m.model !== name ? m.model : '' };
}

/** The composer chip: the readable model name ("Qwen 3.8 Max"), not the raw id. */
export const chipName = (m: Pick<HubModel, 'model' | 'label' | 'pool' | 'storage'>): string => modelRow(m).name;

/** The real provider of a model's key, for rows outside their key group (Recent). */
export function providerName(m: Pick<HubModel, 'secret_id' | 'label' | 'provider' | 'storage' | 'pool'>, secrets: Secret[] = []): string {
	if (isPool(m)) return 'Load-balanced';
	return providerOf(keyOf(m, secrets)).name || (m.storage === 'node' ? 'Your server key' : m.label);
}

/** One group per key (in first-seen order); models keep their order inside it. */
export function groupModels(models: HubModel[]): ModelGroup[] {
	const groups = new Map<string, ModelGroup>();
	for (const m of models) {
		let g = groups.get(m.secret_id);
		if (!g) {
			g = { id: m.secret_id, label: m.label, provider: String(m.provider), models: [] };
			groups.set(m.secret_id, g);
		}
		g.models.push(m);
	}
	return [...groups.values()];
}

export interface ProviderModels {
	/** the provider id ("openai"); "pools" for load-balanced groups */
	id: string;
	/** "OpenAI" */
	title: string;
	models: HubModel[];
}

/**
 * The picker's groups: load-balanced pools first, then one group per provider (in the order Settings
 * lists providers, unknown ones last). Inside a group models keep their order; duplicates (the same
 * key and model listed twice) are dropped.
 */
export function groupByProvider(models: HubModel[]): ProviderModels[] {
	const order = Object.keys(PROVIDER_LABELS);
	const rank = (p: string) => order.indexOf(p) + 1 || 99;
	const seen = new Set<string>();
	const pools: HubModel[] = [];
	const by = new Map<string, HubModel[]>();
	for (const m of models) {
		const id = modelId(m);
		if (seen.has(id)) continue;
		seen.add(id);
		if (m.pool || m.storage === 'pool') {
			pools.push(m);
			continue;
		}
		const p = String(m.provider || 'custom');
		by.set(p, [...(by.get(p) ?? []), m]);
	}
	const out: ProviderModels[] = pools.length ? [{ id: 'pools', title: 'Load-balanced', models: pools }] : [];
	for (const [p, list] of [...by.entries()].sort(([a], [b]) => rank(a) - rank(b))) {
		out.push({ id: `p:${p}`, title: providerLabel(p), models: list });
	}
	return out;
}

/** A clean row name: "anthropic/claude-sonnet-4.5" -> "claude-sonnet-4.5" (the group says the provider). */
export function shortModelName(m: Pick<HubModel, 'model' | 'label'>): string {
	const name = (m.model || '').trim();
	if (!name) return m.label;
	const cut = name.lastIndexOf('/');
	return cut >= 0 && cut < name.length - 1 ? name.slice(cut + 1) : name;
}

/** The quiet second line of a row: which key, and where it runs. */
export function modelSubline(m: Pick<HubModel, 'label' | 'storage' | 'pool'>): string {
	if (m.pool || m.storage === 'pool') return 'Spreads requests over several keys';
	return `${m.label} · ${m.storage === 'hub' ? 'Synus' : 'Your server'}`;
}

export interface RecentRef {
	secret_id: string;
	model: string;
}

export function loadRecent(storage: Pick<Storage, 'getItem'> | undefined = globalThis.localStorage): RecentRef[] {
	try {
		const raw = JSON.parse(storage?.getItem(RECENT_KEY) ?? '[]') as unknown;
		if (!Array.isArray(raw)) return [];
		return raw
			.filter((r): r is RecentRef => !!r && typeof r.secret_id === 'string' && typeof r.model === 'string')
			.slice(0, RECENT_MAX);
	} catch {
		return [];
	}
}

/** Put a pick on top of the recents (no duplicates, at most RECENT_MAX) and persist. */
export function pushRecent(
	m: Pick<HubModel, 'secret_id' | 'model'>,
	storage: Pick<Storage, 'getItem' | 'setItem'> | undefined = globalThis.localStorage
): RecentRef[] {
	const next = [{ secret_id: m.secret_id, model: m.model }, ...loadRecent(storage).filter((r) => modelId(r) !== modelId(m))].slice(0, RECENT_MAX);
	try {
		storage?.setItem(RECENT_KEY, JSON.stringify(next));
	} catch {
		/* ignore */
	}
	return next;
}

/** The recents that still exist in the list, newest first. */
export function recentModels(models: HubModel[], recent: RecentRef[]): HubModel[] {
	const byId = new Map(models.map((m) => [modelId(m), m]));
	return recent.map((r) => byId.get(modelId(r))).filter((m): m is HubModel => !!m);
}
