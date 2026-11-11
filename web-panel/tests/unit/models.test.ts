import { describe, expect, it } from 'vitest';
import type { HubModel } from '$lib/api/types';
import { RECENT_KEY, filterModels, groupModels, loadRecent, pushRecent, recentModels } from '$lib/util/models';

const m = (secret_id: string, model: string, label = 'Key ' + secret_id, provider = 'openrouter'): HubModel => ({
	secret_id,
	model,
	label,
	provider,
	storage: 'hub'
});
const list = [m('a', 'openai/gpt-4.1', 'Work'), m('a', 'anthropic/claude-sonnet-4.5', 'Work'), m('b', 'gemini-2.5-pro', 'Home', 'google'), m('b', 'gemini-2.5-flash', 'Home', 'google')];

function store(initial?: string) {
	const d: Record<string, string> = initial ? { [RECENT_KEY]: initial } : {};
	return { getItem: (k: string) => d[k] ?? null, setItem: (k: string, v: string) => void (d[k] = v) };
}

describe('filterModels', () => {
	it('returns everything for an empty query', () => expect(filterModels(list, '  ')).toHaveLength(4));
	it('matches the model name, provider and label, case-insensitively', () => {
		expect(filterModels(list, 'GPT').map((x) => x.model)).toEqual(['openai/gpt-4.1']);
		expect(filterModels(list, 'google')).toHaveLength(2);
		expect(filterModels(list, 'work')).toHaveLength(2);
	});
	it('needs every word to match', () => {
		expect(filterModels(list, 'gemini flash').map((x) => x.model)).toEqual(['gemini-2.5-flash']);
		expect(filterModels(list, 'gemini gpt')).toEqual([]);
	});
});

describe('groupModels', () => {
	it('groups by key in first-seen order', () => {
		const g = groupModels(list);
		expect(g.map((x) => [x.label, x.models.length])).toEqual([['Work', 2], ['Home', 2]]);
		expect(g[1]?.provider).toBe('google');
	});
});

describe('recents', () => {
	it('keeps the last 5, newest first, without duplicates', () => {
		const s = store();
		for (const n of ['1', '2', '3', '4', '5', '6', '3']) pushRecent(m('a', n), s);
		expect(loadRecent(s).map((r) => r.model)).toEqual(['3', '6', '5', '4', '2']);
	});
	it('survives garbage in storage', () => {
		expect(loadRecent(store('not json'))).toEqual([]);
		expect(loadRecent(store('{"a":1}'))).toEqual([]);
	});
	it('drops recents that no longer exist', () => {
		const r = [{ secret_id: 'b', model: 'gemini-2.5-pro' }, { secret_id: 'gone', model: 'x' }];
		expect(recentModels(list, r).map((x) => x.model)).toEqual(['gemini-2.5-pro']);
	});
});
