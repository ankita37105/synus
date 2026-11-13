import { describe, expect, it } from 'vitest';
import { resolveRun } from '$lib/state/runtarget';
import type { HubModel, Secret } from '$lib/api/types';

// A pool entry from GET /api/models: no key, model = alias, storage "pool".
const secret = (id: string): Secret => ({ id, kind: 'model', label: id, meta: { provider: 'openai', default_model: 'gpt-4.1', storage: 'hub' }, nodes: [], created_at: 0, updated_at: 0 });
const hub: HubModel = { secret_id: 'h1', provider: 'openai', model: 'gpt-4.1', label: 'Cloud key', storage: 'hub' };
const auto: HubModel = { secret_id: '', provider: 'auto', model: 'auto', label: 'Auto', storage: 'hub', auto: true };
const pool: HubModel = { secret_id: '', provider: 'pool', model: 'smart', label: 'Pool: smart', storage: 'pool', pool: true };
const base = { serverPref: 'auto', pinnedNodeId: null as string | null, nodes: [], secrets: [secret('h1')], models: [auto, hub, pool] };

describe('resolveRun with pools', () => {
	it('offers the pool and runs it on the cloud with no key', () => {
		const r = resolveRun({ ...base, secretId: '', model: 'smart' });
		expect(r.usable.some((m) => m.pool)).toBe(true);
		expect(r.selected?.pool).toBe(true);
		expect(r.auto).toBe(false);
		expect(r.nodeId).toBe('cloud');
		expect(r.secretId).toBe('');
		expect(r.model).toBe('smart');
	});
	it('a deleted pool falls back instead of picking another pool', () => {
		const r = resolveRun({ ...base, models: [auto, hub], secretId: '', model: 'smart' });
		expect(r.selected?.secret_id).toBe('h1');
		const other = resolveRun({ ...base, models: [auto, hub, { ...pool, model: 'fast' }], secretId: '', model: 'smart' });
		expect(other.selected?.pool).toBeFalsy();
	});
	it('Auto stays Auto when pools exist and a normal key still works', () => {
		expect(resolveRun({ ...base, secretId: '', model: 'auto' }).auto).toBe(true);
		const k = resolveRun({ ...base, secretId: 'h1', model: 'gpt-4.1' });
		expect(k.selected?.secret_id).toBe('h1');
		expect(k.nodeId).toBe('cloud');
	});
});
