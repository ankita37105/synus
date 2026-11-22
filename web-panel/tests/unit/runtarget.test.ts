import { describe, it, expect } from 'vitest';
import { resolveRun, modelsFromSecrets, nodeReadiness } from '$lib/state/runtarget';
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

	it('a server with hub_llm can use Synus keys: a chosen or pinned server runs them itself', () => {
		const llm = { ...node('a'), caps: ['hub_llm'] } as SynusNode;
		const secrets = [secret('h1', 'hub')];
		const chosen = resolveRun({ ...base, serverPref: 'a', models: [hubModel], secrets, nodes: [llm] });
		expect(chosen.usable.map((m) => m.secret_id)).toEqual(['h1']);
		expect(chosen.nodeId).toBe('a');
		// Auto is offered there too (the hub picks through its model proxy) and keeps the server
		expect(chosen.autoAvailable).toBe(true);
		const pinned = resolveRun({ ...base, pinnedNodeId: 'a', models: [hubModel], secrets, nodes: [llm] });
		expect(pinned.selected?.secret_id).toBe('h1');
		expect(pinned.nodeId).toBe('auto');
		const thread = resolveRun({ ...base, threadNodeId: 'a', models: [hubModel], secrets, nodes: [llm] });
		expect(thread.nodeId).toBe('a');
		// without the capability (or offline) the old rule holds: Synus keys are cloud-only
		const plain = resolveRun({ ...base, serverPref: 'a', models: [hubModel], secrets, nodes: [node('a')] });
		expect(plain.usable).toEqual([]);
		const off = resolveRun({ ...base, serverPref: 'a', models: [hubModel], secrets, nodes: [{ ...llm, status: 'offline' } as SynusNode] });
		expect(off.usable).toEqual([]);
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

describe('resolveRun: Auto model', () => {
	const autoEntry: HubModel = { secret_id: '', provider: 'auto', model: 'auto', label: 'Auto (best for each task)', storage: 'hub' };

	it('is the default for a new user whose run would use a Synus key: sends model "auto" with no key', () => {
		const r = resolveRun({ ...base, models: [hubModel], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.auto).toBe(true);
		expect(r.autoAvailable).toBe(true);
		expect(r.model).toBe('auto');
		expect(r.secretId).toBe('');
		expect(r.nodeId).toBe('cloud');
	});

	it('an explicit "auto" choice passes through and is valid', () => {
		const r = resolveRun({ ...base, model: 'auto', secretId: '', models: [autoEntry, hubModel], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.auto).toBe(true);
		expect(r.model).toBe('auto');
		expect(r.secretId).toBe('');
		expect(r.nodeId).toBe('cloud');
	});

	it('never lists the virtual "auto" entry from the hub as a normal model', () => {
		const r = resolveRun({ ...base, models: [autoEntry, hubModel], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.usable.map((m) => m.model)).toEqual(['gpt-4.1']);
		// only the virtual entry: fall back to the secrets list
		const only = resolveRun({ ...base, models: [autoEntry], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(only.usable.map((m) => m.secret_id)).toEqual(['h1']);
	});

	it('a concrete pick wins over Auto', () => {
		const r = resolveRun({ ...base, secretId: 'h1', model: 'gpt-4.1', models: [autoEntry, hubModel], secrets: [secret('h1', 'hub')], nodes: [] });
		expect(r.auto).toBe(false);
		expect(r.model).toBe('gpt-4.1');
		expect(r.secretId).toBe('h1');
	});

	it('is not the default when server keys are preferred, and is offered on a pinned server with its own key', () => {
		const both = { ...base, models: [hubModel, nodeModel], secrets: [secret('h1', 'hub'), secret('n1', 'node', ['a'])], nodes: [node('a')] };
		const r = resolveRun(both);
		expect(r.auto).toBe(false);
		expect(r.autoAvailable).toBe(true);
		expect(r.selected?.secret_id).toBe('n1');
		// the server holds a key: Auto picks from it (the hub builds the roster from server keys too)
		const pinned = resolveRun({ ...both, pinnedNodeId: 'a', model: 'auto' });
		expect(pinned.autoAvailable).toBe(true);
		expect(pinned.auto).toBe(true);
		expect(pinned.model).toBe('auto');
		expect(pinned.secretId).toBe('');
		expect(pinned.nodeId).toBe('auto');
		expect(pinned.selected?.secret_id).toBe('n1');
	});

	it('is offered with only server keys when an online server holds one (server "Auto")', () => {
		const only = { ...base, models: [nodeModel], secrets: [secret('n1', 'node', ['a'])], nodes: [node('a')] };
		const r = resolveRun({ ...only, model: 'auto' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(true);
		expect(r.nodeId).toBe('auto');
		// not the default: the server key is used as before
		expect(resolveRun(only).auto).toBe(false);
		// that server offline, or Synus cloud chosen: nothing for Auto to use
		expect(resolveRun({ ...only, nodes: [node('a', 'offline')], model: 'auto' }).autoAvailable).toBe(false);
		expect(resolveRun({ ...only, serverPref: 'cloud', model: 'auto' }).autoAvailable).toBe(false);
	});

	it('with nothing usable Auto is not chosen (the hint explains)', () => {
		const r = resolveRun({ ...base, model: 'auto', models: [], secrets: [], nodes: [] });
		expect(r.auto).toBe(false);
		expect(r.model).toBe('');
	});
});

describe('resolveRun: Auto model on server chats', () => {
	const llm = (id: string, status: SynusNode['status'] = 'online') => ({ ...node(id, status), caps: ['hub_llm'] }) as SynusNode;
	const secrets = [secret('h1', 'hub'), secret('n1', 'node', ['a'])];
	const input = { ...base, models: [hubModel, nodeModel], secrets, nodes: [llm('a'), node('b')] };

	it('is offered on a locked server chat when a Synus key exists, and keeps the server', () => {
		const r = resolveRun({ ...input, threadNodeId: 'a', model: 'auto' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(true);
		expect(r.model).toBe('auto');
		expect(r.secretId).toBe('');
		expect(r.nodeId).toBe('a');
		expect(r.pinnedNode?.id).toBe('a');
	});

	it('keeps a chosen server and a pinned project server too', () => {
		const chosen = resolveRun({ ...input, serverPref: 'a', model: 'auto' });
		expect(chosen.auto).toBe(true);
		expect(chosen.nodeId).toBe('a');
		const pinned = resolveRun({ ...input, pinnedNodeId: 'a', model: 'auto' });
		expect(pinned.auto).toBe(true);
		// a project server is resolved by the hub from the project
		expect(pinned.nodeId).toBe('auto');
	});

	it('still sends the server when it is offline (the hub explains)', () => {
		const r = resolveRun({ ...input, nodes: [llm('a', 'offline')], threadNodeId: 'a', model: 'auto' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(true);
		expect(r.nodeId).toBe('a');
	});

	it('is not offered on a server that has no key of its own and cannot use the hub model proxy', () => {
		const r = resolveRun({ ...input, threadNodeId: 'b', model: 'auto' });
		expect(r.autoAvailable).toBe(false);
		expect(r.auto).toBe(false);
		expect(r.nodeId).toBe('b');
	});

	it('is offered on a server that holds its own key even without the hub model proxy', () => {
		const own = [secret('h1', 'hub'), secret('n2', 'node', ['b'])];
		const r = resolveRun({ ...input, secrets: own, models: [hubModel, { ...nodeModel, secret_id: 'n2' }], threadNodeId: 'b', model: 'auto' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(true);
		expect(r.model).toBe('auto');
		expect(r.nodeId).toBe('b');
	});

	it('is offered with only server keys (no Synus key) and keeps the server', () => {
		const r = resolveRun({ ...input, models: [nodeModel], secrets: [secret('n1', 'node', ['a'])], threadNodeId: 'a', model: 'auto' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(true);
		expect(r.model).toBe('auto');
		expect(r.secretId).toBe('');
		expect(r.nodeId).toBe('a');
		expect(r.selected?.secret_id).toBe('n1');
		// offline still offers it (the hub explains with no_server_ready)
		const off = resolveRun({ ...input, models: [nodeModel], secrets: [secret('n1', 'node', ['a'])], nodes: [node('a', 'offline')], threadNodeId: 'a', model: 'auto' });
		expect(off.autoAvailable).toBe(true);
		expect(off.nodeId).toBe('a');
	});

	it('is not offered when neither Synus nor the server has a key', () => {
		const r = resolveRun({ ...input, models: [nodeModel], secrets: [secret('n1', 'node', ['b'])], threadNodeId: 'a', model: 'auto' });
		expect(r.autoAvailable).toBe(false);
		expect(r.auto).toBe(false);
	});

	it('a concrete pick on the server still wins over Auto', () => {
		const r = resolveRun({ ...input, threadNodeId: 'a', secretId: 'n1', model: 'claude' });
		expect(r.auto).toBe(false);
		expect(r.secretId).toBe('n1');
		expect(r.nodeId).toBe('a');
	});

	it('is not the default on a server chat that has its own key', () => {
		const r = resolveRun({ ...input, threadNodeId: 'a' });
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(false);
		expect(r.selected?.secret_id).toBe('n1');
	});

	it('with server "Auto" Auto lets the hub pick an online server that can use Synus keys', () => {
		const r = resolveRun({ ...input, model: 'auto' });
		expect(r.auto).toBe(true);
		expect(r.nodeId).toBe('auto');
	});

	it('without such a server (or with Synus cloud chosen) Auto runs in the cloud', () => {
		const none = resolveRun({ ...input, nodes: [llm('a', 'offline'), node('b')], model: 'auto' });
		expect(none.auto).toBe(true);
		expect(none.nodeId).toBe('cloud');
		const cloud = resolveRun({ ...input, serverPref: 'cloud', model: 'auto' });
		expect(cloud.nodeId).toBe('cloud');
	});
});

describe('resolveRun: a chat that ran on a server', () => {
	const input = {
		...base,
		models: [hubModel, nodeModel],
		secrets: [secret('h1', 'hub'), secret('n1', 'node', ['a'])],
		nodes: [node('a'), node('b')]
	};

	it('sends the thread server instead of "auto" and only offers that server\'s keys', () => {
		const r = resolveRun({ ...input, threadNodeId: 'a' });
		expect(r.nodeId).toBe('a');
		expect(r.pinnedNode?.id).toBe('a');
		expect(r.usable.map((m) => m.secret_id)).toEqual(['n1']);
		// the server holds a key, so Auto is offered (not chosen by default)
		expect(r.autoAvailable).toBe(true);
		expect(r.auto).toBe(false);
	});

	it('still sends the server when it is offline, so the hub can explain (no_server_ready)', () => {
		const r = resolveRun({ ...input, nodes: [node('a', 'offline'), node('b')], threadNodeId: 'a' });
		expect(r.nodeId).toBe('a');
		expect(r.usable).toEqual([]);
	});

	it('ignores the server picker and never treats "cloud" as a pinned server', () => {
		expect(resolveRun({ ...input, threadNodeId: 'a', serverPref: 'b' }).nodeId).toBe('a');
		const c = resolveRun({ ...input, threadNodeId: 'cloud' });
		expect(c.pinnedNode).toBeUndefined();
		expect(c.nodeId).toBe('auto');
	});

	it('a server that no longer exists does not lock the chat', () => {
		const r = resolveRun({ ...input, threadNodeId: 'gone' });
		expect(r.pinnedNode).toBeUndefined();
	});
});

describe('nodeReadiness', () => {
	const n = (p: Partial<SynusNode>): SynusNode => ({ ...node('a'), ...p }) as SynusNode;
	const keyed = [secret('n1', 'node', ['a'])];

	it('maps status, install phase and agent health to a badge', () => {
		expect(nodeReadiness(n({}), keyed)).toBe('ready');
		expect(nodeReadiness(n({ status: 'offline' }), keyed)).toBe('offline');
		expect(nodeReadiness(n({ status: 'installing' }), keyed)).toBe('installing');
		expect(nodeReadiness(n({ install_phase: 'installing_agent' }), keyed)).toBe('installing');
		expect(nodeReadiness(n({ status: 'updating' }), keyed)).toBe('updating');
		expect(nodeReadiness(n({ status: 'error' }), keyed)).toBe('error');
		expect(nodeReadiness(n({ agent_ok: false }), keyed)).toBe('agent_down');
		expect(nodeReadiness(n({ agent_ok: true, install_phase: 'done' }), keyed)).toBe('ready');
	});

	it('flags an online server that holds no model key', () => {
		expect(nodeReadiness(n({}), [secret('n1', 'node', ['b'])])).toBe('no_key');
		// nothing known about keys yet: no badge
		expect(nodeReadiness(n({}), [])).toBe('ready');
	});
});
