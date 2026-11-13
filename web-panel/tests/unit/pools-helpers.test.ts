import { describe, expect, it } from 'vitest';
import {
	STRATEGIES,
	byPriority,
	cooldownLeft,
	draftFromPool,
	formatLatency,
	groupByProvider,
	memberState,
	modelsForKey,
	newDraft,
	newMember,
	poolModels,
	providerLabel,
	storageLabel,
	strategyLabel,
	toInput,
	validateAlias,
	validateDraft,
	type Pool,
	type PoolDraft
} from '$lib/api/pools';
import type { HubModel, Secret } from '$lib/api/types';

const key = (id: string, provider: string, storage: 'hub' | 'node' = 'hub', def = 'm'): Secret => ({
	id,
	kind: 'model',
	label: `Key ${id}`,
	meta: { provider: provider as never, storage, default_model: def },
	nodes: [],
	created_at: 0,
	updated_at: 0
});

function draft(over: Partial<PoolDraft> = {}): PoolDraft {
	return {
		...newDraft(),
		alias: 'smart',
		members: [newMember('a', 'gpt-4.1'), newMember('b', 'claude-sonnet-5-5')],
		...over
	};
}

describe('validateAlias', () => {
	it('accepts slugs', () => {
		for (const a of ['smart', 'fast-1', 'a.b_c', 'x', 'a'.repeat(32), ' Smart ']) expect(validateAlias(a)).toBeNull();
	});
	it('asks for a name when empty', () => expect(validateAlias('  ')).toMatch(/name/i));
	it('rejects the reserved auto name in any case', () => {
		expect(validateAlias('auto')).toMatch(/auto/);
		expect(validateAlias('AUTO')).toMatch(/auto/);
	});
	it('rejects spaces, symbols and long names', () => {
		expect(validateAlias('my pool')).toMatch(/lowercase/);
		expect(validateAlias('pool!')).toMatch(/lowercase/);
		expect(validateAlias('a'.repeat(33))).toMatch(/32/);
	});
});

describe('validateDraft', () => {
	it('passes a good draft', () => expect(validateDraft(draft()).ok).toBe(true));
	it('needs a valid unique alias', () => {
		expect(validateDraft(draft({ alias: '' })).errors.alias).toBeTruthy();
		expect(validateDraft(draft(), ['smart']).errors.alias).toMatch(/already/);
		expect(validateDraft(draft({ alias: 'Smart' }), ['smart']).errors.alias).toMatch(/already/);
	});
	it('needs at least one member and at most 16', () => {
		expect(validateDraft(draft({ members: [] })).errors.members).toMatch(/at least one/);
		const many = Array.from({ length: 17 }, (_, i) => newMember(`k${i}`, 'm'));
		expect(validateDraft(draft({ members: many })).errors.members).toMatch(/16/);
	});
	it('flags a duplicate key+model, an empty model and a bad weight on the member', () => {
		const a = newMember('a', 'm1');
		const dup = newMember('a', 'm1');
		const noModel = newMember('b', '');
		const badW = newMember('c', 'm');
		badW.weight = '0';
		const r = validateDraft(draft({ members: [a, dup, noModel, badW] }));
		expect(r.ok).toBe(false);
		expect(r.errors.member[a.key]).toBeUndefined();
		expect(r.errors.member[dup.key]).toMatch(/already/);
		expect(r.errors.member[noModel.key]).toMatch(/Choose/);
		expect(r.errors.member[badW.key]).toMatch(/Weight/);
	});
	it('checks limits only when filled in and the advanced numbers', () => {
		const m = newMember('a', 'm');
		m.rpm_limit = 'abc';
		expect(validateDraft(draft({ members: [m] })).errors.member[m.key]).toMatch(/per minute/);
		m.rpm_limit = '';
		expect(validateDraft(draft({ members: [m] })).ok).toBe(true);
		expect(validateDraft(draft({ allowed_fails: '0' })).errors.advanced).toMatch(/1 to 100/);
		expect(validateDraft(draft({ cooldown_s: '99999' })).errors.advanced).toMatch(/3600/);
	});
});

describe('toInput', () => {
	it('normalises the alias and numbers; limits are sent only when set', () => {
		const m = newMember('a', ' gpt-4.1 ');
		m.weight = '3';
		m.rpm_limit = '60';
		const i = toInput(draft({ alias: ' Smart ', strategy: 'weighted', members: [m, newMember('b', 'x')] }));
		expect(i.alias).toBe('smart');
		expect(i.allowed_fails).toBe(3);
		expect(i.cooldown_s).toBe(60);
		expect(i.members[0]).toEqual({ secret_id: 'a', model: 'gpt-4.1', weight: 3, priority: 0, enabled: true, rpm_limit: 60 });
		expect(i.members[1]).not.toHaveProperty('rpm_limit');
		expect(i.members[1]).not.toHaveProperty('tpm_limit');
	});
	it('uses the list order as priority for "Try in order"', () => {
		const i = toInput(draft({ strategy: 'priority', members: [newMember('a', 'x'), newMember('b', 'y'), newMember('c', 'z')] }));
		expect(i.members.map((m) => m.priority)).toEqual([0, 1, 2]);
	});
	it('keeps the disabled flag', () => {
		const m = newMember('a', 'x');
		m.enabled = false;
		expect(toInput(draft({ members: [m] })).members[0]!.enabled).toBe(false);
	});
});

describe('draftFromPool', () => {
	const pool: Pool = {
		id: 'p1',
		alias: 'fast',
		strategy: 'latency',
		allowed_fails: 5,
		cooldown_s: 120,
		retry_budget: 2,
		members: [{ secret_id: 'a', model: 'm', weight: 2, priority: 1, enabled: false, rpm_limit: 30, tpm_limit: null }]
	};
	it('round-trips through toInput', () => {
		const d = draftFromPool(pool);
		expect(d.members[0]!.rpm_limit).toBe('30');
		expect(d.members[0]!.tpm_limit).toBe('');
		const i = toInput(d);
		expect(i).toMatchObject({ alias: 'fast', strategy: 'latency', allowed_fails: 5, cooldown_s: 120 });
		expect(i.members[0]).toEqual({ secret_id: 'a', model: 'm', weight: 2, priority: 1, enabled: false, rpm_limit: 30 });
	});
});

describe('wording', () => {
	it('names the strategies in plain words', () => {
		expect(STRATEGIES.map((s) => s.label)).toEqual(['Try in order', 'Spread by weight', 'Least busy', 'Fastest']);
		expect(strategyLabel('weighted')).toBe('Spread by weight');
		expect(strategyLabel('weird')).toBe('weird');
	});
	it('describes member states', () => {
		expect(memberState({ state: 'ok' }).tone).toBe('done');
		expect(memberState({ state: 'cooldown' }).label).toBe('Cooling down');
		expect(memberState({ state: 'auth_failed' }).tone).toBe('error');
		expect(memberState(undefined).label).toBe('Unknown');
	});
	it('formats latency and cooldowns', () => {
		expect(formatLatency(undefined)).toBe('');
		expect(formatLatency(184.4)).toBe('184 ms');
		expect(formatLatency(2400)).toBe('2.4 s');
		const now = Date.parse('2026-01-01T00:00:00Z');
		expect(cooldownLeft('2026-01-01T00:00:42Z', now)).toBe('42s');
		expect(cooldownLeft('2026-01-01T00:05:00Z', now)).toBe('5 min');
		expect(cooldownLeft('2025-12-31T23:59:00Z', now)).toBeNull();
		expect(cooldownLeft(undefined, now)).toBeNull();
		expect(cooldownLeft((now + 30_000) / 1000, now)).toBe('30s'); // unix seconds
	});
	it('sorts by priority without mutating', () => {
		const l = [{ priority: 2 }, { priority: 0 }, { priority: 1 }];
		expect(byPriority(l).map((x) => x.priority)).toEqual([0, 1, 2]);
		expect(l[0]!.priority).toBe(2);
	});
});

describe('providers and keys', () => {
	it('groups keys by provider in a stable order and ignores env secrets', () => {
		const env = { ...key('e', 'openai'), kind: 'env' as const };
		const g = groupByProvider([key('1', 'openrouter'), key('2', 'openai'), key('3', 'anthropic'), key('4', 'openai'), env, key('5', 'mystery')]);
		expect(g.map((x) => x.label)).toEqual(['OpenAI', 'Anthropic', 'OpenRouter', 'Mystery']);
		expect(g[0]!.keys.map((k) => k.id)).toEqual(['2', '4']);
	});
	it('labels providers and storage', () => {
		expect(providerLabel('xai')).toBe('xAI');
		expect(providerLabel('')).toBe('Other');
		expect(storageLabel(key('a', 'openai', 'hub'))).toBe('On Synus');
		expect(storageLabel(key('a', 'openai', 'node'))).toBe('Locked to my server');
	});
	it('lists a key’s models with its default first and no duplicates', () => {
		const models: HubModel[] = [
			{ secret_id: 'a', provider: 'openai', model: 'o4-mini', label: 'A', storage: 'hub' },
			{ secret_id: 'a', provider: 'openai', model: 'gpt-4.1', label: 'A', storage: 'hub' },
			{ secret_id: 'b', provider: 'openai', model: 'other', label: 'B', storage: 'hub' },
			{ secret_id: '', provider: 'pool', model: 'smart', label: 'Pool: smart', storage: 'pool', pool: true }
		];
		expect(modelsForKey(key('a', 'openai', 'hub', 'gpt-4.1'), models)).toEqual(['gpt-4.1', 'o4-mini']);
		expect(poolModels(models).map((m) => m.model)).toEqual(['smart']);
	});
});
