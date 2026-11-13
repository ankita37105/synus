// Model pools ("load balancing"): REST wrappers, types and the pure helpers the Models settings use
// (alias validation, strategy wording, draft <-> payload mapping, health wording).
// See docs/SYNUS-API.md "Model pools".
import { request } from './client';
import type { HubModel, ModelMeta, Secret } from './types';

export type PoolStrategy = 'priority' | 'weighted' | 'least_busy' | 'latency';

export interface PoolMember {
	secret_id: string;
	model: string;
	weight: number;
	priority: number;
	enabled: boolean;
	rpm_limit?: number | null;
	tpm_limit?: number | null;
	/** of the key (added by the hub) */
	storage?: string;
	label?: string;
}

export interface Pool {
	id: string;
	alias: string;
	strategy: PoolStrategy;
	allowed_fails: number;
	cooldown_s: number;
	retry_budget: number;
	members: PoolMember[];
	created_at?: string | number;
}

export interface PoolInput {
	alias: string;
	strategy: PoolStrategy;
	allowed_fails: number;
	cooldown_s: number;
	retry_budget?: number;
	members: {
		secret_id: string;
		model: string;
		weight: number;
		priority: number;
		enabled: boolean;
		rpm_limit?: number;
		tpm_limit?: number;
	}[];
}

export interface PoolTestResult {
	secret_id: string;
	model: string;
	ok: boolean;
	latency_ms?: number;
	error?: string;
}

export type MemberState = 'ok' | 'cooldown' | 'auth_failed' | 'off' | 'server_locked';

export interface MemberHealth {
	secret_id: string;
	model: string;
	enabled: boolean;
	state: MemberState;
	fails: number;
	cooldown_until?: string | number;
	auth_failed?: boolean;
	in_flight: number;
	latency_ms?: number;
	successes: number;
	failures: number;
	last_error?: string;
}

export interface PoolHealth {
	pool_id: string;
	alias: string;
	strategy: PoolStrategy;
	members: MemberHealth[];
}

export const poolsApi = {
	list: async () => (await request<{ pools: Pool[] }>('/api/pools')).pools ?? [],
	create: async (b: PoolInput) => (await request<{ pool: Pool }>('/api/pools', { method: 'POST', body: b })).pool,
	update: async (id: string, b: Partial<PoolInput>) =>
		(await request<{ pool: Pool }>(`/api/pools/${encodeURIComponent(id)}`, { method: 'PUT', body: b })).pool,
	remove: (id: string) => request<void>(`/api/pools/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	test: async (id: string) =>
		(await request<{ results: PoolTestResult[] }>(`/api/pools/${encodeURIComponent(id)}/test`, { method: 'POST', body: {} })).results ?? [],
	health: (id: string) => request<PoolHealth>(`/api/pools/${encodeURIComponent(id)}/health`)
};

// ---- wording ----

export const STRATEGIES: { value: PoolStrategy; label: string; hint: string }[] = [
	{ value: 'priority', label: 'Try in order', hint: 'Always uses the first key that works, and moves to the next when it fails.' },
	{ value: 'weighted', label: 'Spread by weight', hint: 'Shares requests between keys. A key with weight 2 gets twice as many as weight 1.' },
	{ value: 'least_busy', label: 'Least busy', hint: 'Sends each request to the key with the fewest requests running right now.' },
	{ value: 'latency', label: 'Fastest', hint: 'Prefers the key that has been answering fastest lately.' }
];

export function strategyLabel(s: string): string {
	return STRATEGIES.find((x) => x.value === s)?.label ?? s;
}

export const MEMBER_STATE: Record<MemberState, { label: string; tone: 'done' | 'waiting' | 'error' | 'idle' }> = {
	ok: { label: 'Working', tone: 'done' },
	cooldown: { label: 'Cooling down', tone: 'waiting' },
	auth_failed: { label: 'Key rejected', tone: 'error' },
	off: { label: 'Turned off', tone: 'idle' },
	server_locked: { label: 'On your server only', tone: 'idle' }
};

export function memberState(h: Pick<MemberHealth, 'state'> | undefined): { label: string; tone: 'done' | 'waiting' | 'error' | 'idle' } {
	return (h && MEMBER_STATE[h.state]) || { label: 'Unknown', tone: 'idle' };
}

export const formatLatency = (ms: number | undefined): string =>
	ms == null ? '' : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`;

/** "42s" / "3 min": how long until a cooling member is tried again (null when it is not cooling). */
export function cooldownLeft(until: string | number | undefined, now = Date.now()): string | null {
	if (until == null || until === '') return null;
	const t = typeof until === 'number' ? (until < 1e12 ? until * 1000 : until) : Date.parse(until);
	if (!Number.isFinite(t)) return null;
	const s = Math.ceil((t - now) / 1000);
	if (s <= 0) return null;
	return s < 90 ? `${s}s` : `${Math.ceil(s / 60)} min`;
}

// ---- validation ----

export const ALIAS_RE = /^[a-z0-9._-]{1,32}$/;
export const MAX_MEMBERS = 16;

/** null when fine. */
export function validateAlias(raw: string): string | null {
	const a = raw.trim().toLowerCase();
	if (!a) return 'Give the group a name, for example smart or fast.';
	if (a === 'auto') return '"auto" is taken by the built-in Auto model. Pick another name.';
	if (a.length > 32) return 'Use at most 32 characters.';
	if (!ALIAS_RE.test(a)) return 'Use only lowercase letters, numbers, dots, dashes or underscores (no spaces).';
	return null;
}

export interface MemberDraft {
	key: string; // client-side id for the keyed each
	secret_id: string;
	model: string;
	weight: string;
	priority: string;
	enabled: boolean;
	rpm_limit: string;
	tpm_limit: string;
}

export interface PoolDraft {
	alias: string;
	strategy: PoolStrategy;
	allowed_fails: string;
	cooldown_s: string;
	members: MemberDraft[];
}

let seq = 0;
export const newMember = (secret_id = '', model = ''): MemberDraft => ({
	key: `m${++seq}`,
	secret_id,
	model,
	weight: '1',
	priority: '0',
	enabled: true,
	rpm_limit: '',
	tpm_limit: ''
});

export const newDraft = (): PoolDraft => ({ alias: '', strategy: 'priority', allowed_fails: '3', cooldown_s: '60', members: [] });

export function draftFromPool(p: Pool): PoolDraft {
	return {
		alias: p.alias,
		strategy: p.strategy,
		allowed_fails: String(p.allowed_fails ?? 3),
		cooldown_s: String(p.cooldown_s ?? 60),
		members: p.members.map((m) => ({
			key: `m${++seq}`,
			secret_id: m.secret_id,
			model: m.model,
			weight: String(m.weight ?? 1),
			priority: String(m.priority ?? 0),
			enabled: m.enabled !== false,
			rpm_limit: m.rpm_limit ? String(m.rpm_limit) : '',
			tpm_limit: m.tpm_limit ? String(m.tpm_limit) : ''
		}))
	};
}

const intIn = (s: string, lo: number, hi: number): number | null => {
	const t = String(s ?? "").trim();
	if (!/^-?\d+$/.test(t)) return null;
	const n = Number(t);
	return n >= lo && n <= hi ? n : null;
};

export interface DraftErrors {
	alias?: string;
	members?: string;
	advanced?: string;
	/** by member key */
	member: Record<string, string>;
}

/** Field-level problems of a draft; `ok` when it can be sent. `taken` = aliases of the user's other pools. */
export function validateDraft(d: PoolDraft, taken: string[] = []): { ok: boolean; errors: DraftErrors } {
	const errors: DraftErrors = { member: {} };
	const aliasErr = validateAlias(d.alias);
	if (aliasErr) errors.alias = aliasErr;
	else if (taken.includes(d.alias.trim().toLowerCase())) errors.alias = 'You already have a group with this name.';
	if (d.members.length === 0) errors.members = 'Add at least one key to the group.';
	else if (d.members.length > MAX_MEMBERS) errors.members = `A group holds at most ${MAX_MEMBERS} keys.`;
	const seen = new Set<string>();
	for (const m of d.members) {
		if (!m.secret_id || !m.model.trim()) errors.member[m.key] = 'Choose a key and a model.';
		else if (seen.has(`${m.secret_id}|${m.model.trim()}`)) errors.member[m.key] = 'This key and model are already in the group.';
		else if (intIn(m.weight, 1, 1000) == null) errors.member[m.key] = 'Weight must be a whole number from 1 to 1000.';
		else if (intIn(m.priority, -1000, 1000) == null) errors.member[m.key] = 'Order must be a whole number.';
		else if (m.rpm_limit.trim() && intIn(m.rpm_limit, 1, 100_000_000) == null) errors.member[m.key] = 'Requests per minute must be a positive number.';
		else if (m.tpm_limit.trim() && intIn(m.tpm_limit, 1, 100_000_000) == null) errors.member[m.key] = 'Tokens per minute must be a positive number.';
		seen.add(`${m.secret_id}|${m.model.trim()}`);
	}
	if (intIn(d.allowed_fails, 1, 100) == null) errors.advanced = 'Failures before pausing must be 1 to 100.';
	else if (intIn(d.cooldown_s, 1, 3600) == null) errors.advanced = 'Pause time must be 1 to 3600 seconds.';
	const ok = !errors.alias && !errors.members && !errors.advanced && Object.keys(errors.member).length === 0;
	return { ok, errors };
}

/** The request body for a valid draft. For "Try in order" the list order becomes the priority. */
export function toInput(d: PoolDraft): PoolInput {
	return {
		alias: d.alias.trim().toLowerCase(),
		strategy: d.strategy,
		allowed_fails: intIn(d.allowed_fails, 1, 100) ?? 3,
		cooldown_s: intIn(d.cooldown_s, 1, 3600) ?? 60,
		members: d.members.map((m, i) => {
			const rpm = intIn(m.rpm_limit, 1, 100_000_000);
			const tpm = intIn(m.tpm_limit, 1, 100_000_000);
			return {
				secret_id: m.secret_id,
				model: m.model.trim(),
				weight: intIn(m.weight, 1, 1000) ?? 1,
				priority: d.strategy === 'priority' ? i : (intIn(m.priority, -1000, 1000) ?? 0),
				enabled: m.enabled,
				...(rpm != null ? { rpm_limit: rpm } : {}),
				...(tpm != null ? { tpm_limit: tpm } : {})
			};
		})
	};
}

/** Members sorted the way "Try in order" uses them. */
export const byPriority = <T extends { priority: number }>(l: T[]): T[] => [...l].sort((a, b) => a.priority - b.priority);

// ---- providers & keys ----

export const PROVIDER_LABELS: Record<string, string> = {
	openai: 'OpenAI',
	anthropic: 'Anthropic',
	openrouter: 'OpenRouter',
	google: 'Google',
	xai: 'xAI',
	groq: 'Groq',
	deepseek: 'DeepSeek',
	mistral: 'Mistral',
	together: 'Together',
	fireworks: 'Fireworks',
	ollama: 'Ollama',
	custom: 'Custom (OpenAI-compatible)'
};
export const providerLabel = (p: string): string => PROVIDER_LABELS[p] ?? (p ? p.charAt(0).toUpperCase() + p.slice(1) : 'Other');

export interface ProviderGroup {
	provider: string;
	label: string;
	keys: Secret[];
}

/** The user's model keys grouped by provider, in the order the providers are listed above. */
export function groupByProvider(secrets: Secret[]): ProviderGroup[] {
	const order = Object.keys(PROVIDER_LABELS);
	const by = new Map<string, Secret[]>();
	for (const s of secrets) {
		if (s.kind !== 'model') continue;
		const p = (s.meta as ModelMeta).provider || 'custom';
		by.set(p, [...(by.get(p) ?? []), s]);
	}
	return [...by.entries()]
		.sort(([a], [b]) => (order.indexOf(a) + 1 || 99) - (order.indexOf(b) + 1 || 99))
		.map(([provider, keys]) => ({ provider, label: providerLabel(provider), keys }));
}

/** Where the key lives, in the words used across the app. */
export const storageLabel = (s: Secret): string => ((s.meta as ModelMeta).storage === 'hub' ? 'On Synus' : 'Locked to my server');

/** Model names to offer for a key: what the hub lists for it, plus its default model. */
export function modelsForKey(secret: Secret, models: HubModel[]): string[] {
	const out: string[] = [];
	const def = (secret.meta as ModelMeta).default_model;
	if (def) out.push(def);
	for (const m of models) if (m.secret_id === secret.id && m.model && !m.pool && !out.includes(m.model)) out.push(m.model);
	return out;
}

/** Pool entries the hub adds to GET /api/models. */
export const poolModels = (models: HubModel[]): HubModel[] => models.filter((m) => m.pool);
