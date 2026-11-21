// Helpers for the composer's model picker: search, grouping by key and the "recently used" list.
// Only ids and model names are stored (never a key value).
import type { HubModel } from '$lib/api/types';
import { PROVIDER_LABELS, providerLabel } from '$lib/api/pools';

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

/** Case-insensitive match on model name, provider and key label; every word of the query must match. */
export function filterModels(models: HubModel[], query: string): HubModel[] {
	const words = query.toLowerCase().split(/\s+/).filter(Boolean);
	if (!words.length) return models;
	return models.filter((m) => {
		const hay = `${m.model} ${m.provider} ${m.label}`.toLowerCase();
		return words.every((w) => hay.includes(w));
	});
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
