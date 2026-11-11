// Helpers for the composer's model picker: search, grouping by key and the "recently used" list.
// Only ids and model names are stored (never a key value).
import type { HubModel } from '$lib/api/types';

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
