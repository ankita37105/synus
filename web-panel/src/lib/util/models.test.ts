// The key-based picker helpers (the older provider grouping is covered in tests/unit/models.test.ts).
import { describe, expect, it } from 'vitest';
import type { HubModel, Secret, SynusNode } from '$lib/api/types';
import { chipName, filterModels, groupByKey, modelRow, providerName } from './models';

const sec = (id: string, label: string, provider: string, base_url?: string, storage: 'hub' | 'node' = 'hub', nodes: string[] = []): Secret => ({
	id,
	kind: 'model',
	label,
	meta: { provider: provider as never, ...(base_url ? { base_url } : {}), storage },
	nodes,
	created_at: 0,
	updated_at: 0
});
const m = (secret_id: string, model: string, label: string, provider: string, storage: HubModel['storage'] = 'hub'): HubModel => ({ secret_id, model, label, provider, storage });

const secrets = [
	sec('c', 'apiclaw', 'custom', 'https://apiclaw.biz/v1'),
	sec('r', 'Gateway', 'custom', 'https://openrouter.ai/api/v1'),
	sec('o', 'Work', 'openai'),
	sec('v', 'box', 'custom', undefined, 'node', ['n1'])
];
const nodes: Pick<SynusNode, 'id' | 'name'>[] = [{ id: 'n1', name: 'Fast VPS' }];
const list = [
	m('c', 'apiclaw/qwen3.8-max-0902', 'apiclaw', 'custom'),
	m('c', 'kimi-k3.1-pro', 'apiclaw', 'custom'),
	m('r', 'anthropic/claude-sonnet-4.5', 'Gateway', 'custom'),
	m('o', 'gpt-4.1', 'Work', 'openai'),
	m('v', 'deepseek-chat', 'box', 'custom', 'node'),
	{ secret_id: '', model: 'smart', label: 'smart', provider: 'pool', storage: 'pool', pool: true } as HubModel
];

describe('groupByKey', () => {
	it('puts pools first, then one group per key titled with the real provider', () => {
		const g = groupByKey(list, secrets, nodes);
		expect(g.map((x) => [x.title, x.note])).toEqual([
			['Load-balanced', ''],
			['APIClaw', ''],
			['OpenRouter', 'Gateway'],
			['OpenAI', 'Work'],
			['Your server key · Fast VPS', '']
		]);
		expect(g.map((x) => x.title).join(' ')).not.toContain('Custom');
		expect(g[1].models).toHaveLength(2);
	});

	it('drops duplicates and works without secrets', () => {
		const g = groupByKey([list[0], list[0]]);
		expect(g).toHaveLength(1);
		expect(g[0].models).toHaveLength(1);
		expect(g[0].title).toBe('APIClaw'); // from the label alone
	});

	it('names the provider of a server key when it is known', () => {
		const g = groupByKey([m('s', 'gpt-4.1', 'Server', 'openai', 'node')], [sec('s', 'Server', 'openai', undefined, 'node', ['n1'])], nodes);
		expect(g[0]).toMatchObject({ title: 'OpenAI', note: 'Your server key · Fast VPS' });
	});
});

describe('rows and the chip', () => {
	it('shows the readable name, the maker and the raw id', () => {
		expect(modelRow(list[0], 'APIClaw')).toEqual({ name: 'Qwen 3.8 Max', vendor: 'Qwen', id: 'apiclaw/qwen3.8-max-0902' });
		expect(modelRow(list[1], 'APIClaw').vendor).toBe('Moonshot');
	});
	it('hides a maker tag that only repeats the provider', () => {
		expect(modelRow(list[3], 'OpenAI').vendor).toBe('');
		expect(modelRow(list[3], 'OpenRouter').vendor).toBe('OpenAI');
	});
	it('keeps a pool alias as is', () => {
		expect(modelRow(list[5])).toEqual({ name: 'smart', vendor: '', id: '' });
		expect(chipName(list[5])).toBe('smart');
	});
	it('the chip shows the readable name', () => {
		expect(chipName(list[0])).toBe('Qwen 3.8 Max');
		expect(chipName({ model: '', label: 'Key', storage: 'hub' })).toBe('Key');
	});
	it('says the provider for rows outside a key group', () => {
		expect(providerName(list[2], secrets)).toBe('OpenRouter');
		expect(providerName(list[4], secrets)).toBe('Your server key');
	});
});

describe('filterModels (with keys)', () => {
	it('matches the readable name, maker, provider and host', () => {
		expect(filterModels(list, 'qwen 3.8', secrets).map((x) => x.model)).toEqual(['apiclaw/qwen3.8-max-0902']);
		expect(filterModels(list, 'moonshot', secrets).map((x) => x.model)).toEqual(['kimi-k3.1-pro']);
		expect(filterModels(list, 'openrouter anthropic', secrets)).toHaveLength(1);
		expect(filterModels(list, 'apiclaw.biz', secrets)).toHaveLength(2);
		expect(filterModels(list, 'gpt-4.1', secrets)).toHaveLength(1);
	});
});
