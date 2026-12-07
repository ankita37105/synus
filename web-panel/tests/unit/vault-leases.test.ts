// @vitest-environment node
// An open vault renews the hub's 15 minute lease of private connectors from the stored connector_dek.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { dekForHub, dekForVault } from '$lib/vault/connector';
import { newConnectorKey } from '$lib/util/connectors';
import type { VaultItem } from '$lib/vault/items';

const api = vi.hoisted(() => ({
	connectors: [] as { id: string; private?: boolean; unlocked_until?: number }[],
	unlocked: [] as [string, string][]
}));
vi.mock('$lib/api', () => ({
	connectorsApi: {
		list: async () => ({ connectors: api.connectors, available: [] }),
		unlock: async (id: string, key: string) => {
			api.unlocked.push([id, key]);
		}
	}
}));
const { renewPrivateConnectors } = await import('$lib/vault/leases');

const NOW = 1_800_000_000_000;
const dek = newConnectorKey();
const item = (connectorId: string, d = dekForVault(dek)): VaultItem =>
	({ id: 'i_' + connectorId, type: 'connector_dek', version: 1, payload: { v: 1, label: 'c', connector_id: connectorId, dek: d }, wrapped_ik: '', label: 'c', created_at: 0, updated_at: 0 }) as VaultItem;

beforeEach(() => {
	api.connectors = [];
	api.unlocked = [];
});

describe('renewPrivateConnectors', () => {
	it('unlocks private connectors whose lease is missing or nearly over, with the key in hub format', async () => {
		api.connectors = [
			{ id: 'a', private: true },
			{ id: 'b', private: true, unlocked_until: NOW / 1000 + 60 },
			{ id: 'c', private: true, unlocked_until: NOW / 1000 + 14 * 60 },
			{ id: 'd' }
		];
		const done = await renewPrivateConnectors([item('a'), item('b'), item('c'), item('d')], NOW);
		expect(done).toEqual(['a', 'b']);
		expect(api.unlocked).toEqual([
			['a', dekForHub(dekForVault(dek))],
			['b', dekForHub(dekForVault(dek))]
		]);
	});

	it('skips connectors without a stored key and does nothing when the vault holds no connector keys', async () => {
		api.connectors = [{ id: 'x', private: true }];
		expect(await renewPrivateConnectors([item('other')], NOW)).toEqual([]);
		expect(await renewPrivateConnectors([], NOW)).toEqual([]);
		expect(api.unlocked).toEqual([]);
	});
});
