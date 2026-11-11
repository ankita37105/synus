import { describe, it, expect } from 'vitest';
import { resolveRun, modelsFromSecrets } from '$lib/state/runtarget';
import type { HubModel, Secret, SynusNode } from '$lib/api/types';

const node = (id: string, status: SynusNode['status'] = 'online'): SynusNode =>
	({ id, name: id, status, host: '', port: 22, host_fingerprint: '', pubkey: '', agent_version: '', resources: null, last_seen: 0, created_at: 0 }) as SynusNode;
const secret = (id: string, storage: 'hub' | 'node', nodes: string[] = []): Secret => ({
	id,
	kind: 'model',
	label: id,
	meta: { provider: 'openai', default_model: 'gpt-4.1', storage },
	nodes,
	created_at: 0,
	updated_at: 0
});
const hubModel: HubModel = { secret_id: 'h1', provider: 'openai', model: 'gpt-4.1', label: 'Cloud key', storage: 'hub' };
const nodeModel: HubModel = { secret_id: 'n1', provider: 'anthropic', model: 'claude', label: 'Server key', storage: 'node' };
const base = { serverPref: 'auto', secretId: '', model: '', pinnedNodeId: null as string | null };

describe('resolveRun', () => {
	it('with no server and only a Synus key runs on the cloud', () => {
		const r = resolveRun({ ...base, models: [hubModel], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.selected?.secret_id).toBe('h1');
		expect(r.nodeId).toBe('cloud');
	});

	it('with nothing usable sends "auto" so the hub answers no_server_available', () => {
		const r = resolveRun({ ...base, models: [], secrets: [], nodes: [] });
		expect(r.selected).toBeUndefined();
		expect(r.nodeId).toBe('auto');
	});

	it('prefers server keys under Auto but lets the user pick the cloud key', () => {
		const input = { ...base, models: [hubModel, nodeModel], secrets: [secret('h1', 'hub'), secret('n1', 'node', ['a'])], nodes: [node('a')] };
		expect(resolveRun(input).selected?.secret_id).toBe('n1');
		expect(resolveRun(input).nodeId).toBe('auto');
		const picked = resolveRun({ ...input, secretId: 'h1', model: 'gpt-4.1' });
		expect(picked.selected?.secret_id).toBe('h1');
		expect(picked.nodeId).toBe('cloud');
	});

	it('"Synus cloud" in the server picker only offers Synus keys', () => {
		const r = resolveRun({
			...base,
			serverPref: 'cloud',
			models: [hubModel, nodeModel],
			secrets: [secret('h1', 'hub'), secret('n1', 'node', ['a'])],
			nodes: [node('a')]
		});
		expect(r.usable.map((m) => m.secret_id)).toEqual(['h1']);
		expect(r.nodeId).toBe('cloud');
	});

	it('cloud picked without any Synus key still says cloud (the hub explains)', () => {
		const r = resolveRun({ ...base, serverPref: 'cloud', models: [nodeModel], secrets: [secret('n1', 'node', ['a'])], nodes: [node('a')] });
		expect(r.selected).toBeUndefined();
		expect(r.nodeId).toBe('cloud');
	});

	it('a chosen server keeps only its own keys and is sent as node_id', () => {
		const secrets = [secret('h1', 'hub'), secret('n1', 'node', ['a'])];
		const nodes = [node('a'), node('b')];
		const other = resolveRun({ ...base, serverPref: 'b', models: [hubModel, nodeModel], secrets, nodes });
		expect(other.usable).toEqual([]);
		const own = resolveRun({ ...base, serverPref: 'a', models: [hubModel, nodeModel], secrets, nodes });
		expect(own.nodeId).toBe('a');
		expect(own.selected?.secret_id).toBe('n1');
	});

	it('a project pinned to a server cannot use Synus keys and sends "auto"', () => {
		const r = resolveRun({
			...base,
			pinnedNodeId: 'a',
			models: [hubModel, nodeModel],
			secrets: [secret('h1', 'hub'), secret('n1', 'node', ['a'])],
			nodes: [node('a')]
		});
		expect(r.usable.map((m) => m.secret_id)).toEqual(['n1']);
		expect(r.nodeId).toBe('auto');
	});

	it('an offline server does not offer its keys', () => {
		const r = resolveRun({ ...base, models: [nodeModel], secrets: [secret('n1', 'node', ['a'])], nodes: [node('a', 'offline')] });
		expect(r.usable).toEqual([]);
	});

	it('falls back to the secrets list when the hub has no /api/models', () => {
		expect(modelsFromSecrets([secret('h1', 'hub'), secret('n1', 'node', ['a'])]).map((m) => m.storage)).toEqual(['hub', 'node']);
		const r = resolveRun({ ...base, models: [], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.nodeId).toBe('cloud');
	});

	it('remembers which model of a key was chosen', () => {
		const a: HubModel = { ...hubModel, model: 'gpt-4.1' };
		const b: HubModel = { ...hubModel, model: 'o4-mini' };
		const r = resolveRun({ ...base, secretId: 'h1', model: 'o4-mini', models: [a, b], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.selected?.model).toBe('o4-mini');
	});
});
