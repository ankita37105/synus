// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { loadSodium } from '$lib/vault/sodium';
import { b64d } from '$lib/vault/encoding';
import { newIk, openPayload, sealPayload, unwrapIk, validatePayload, wrapIk, newUvk, isConnectorDek } from '$lib/vault/crypto';
import { connectorDekPayload, dekForHub, dekForVault, dekOf, findConnectorDek } from '$lib/vault/connector';
import { newConnectorKey, validConnectorKey } from '$lib/util/connectors';
import type { VaultItem } from '$lib/vault/items';

await loadSodium();

const U = 'u_test';
const ID = 'CCCCCCCCCCCCCCCCCCCCCC';
const item = (id: string, type: VaultItem['type'], payload: Record<string, unknown>): VaultItem =>
	({ id, type, version: 1, payload, wrapped_ik: '', label: String(payload.label ?? ''), created_at: 0, updated_at: 0 }) as VaultItem;
const vaultDek = () => dekForVault(newConnectorKey());

describe('connector_dek', () => {
	it('round-trips a browser-made DEK through the item seal (padded, bound to user/id/type/version)', () => {
		const uvk = newUvk();
		const ik = newIk();
		const dek = vaultDek();
		const payload = connectorDekPayload([], 'c_abc', 'Gmail', dek);
		expect(payload.label).toBe('connector Gmail');
		const wrapped = wrapIk(uvk, U, ID, 'connector_dek', ik);
		expect(unwrapIk(uvk, U, ID, 'connector_dek', wrapped)).toEqual(ik);
		const ct = sealPayload(ik, U, ID, 'connector_dek', 1, payload);
		expect((b64d(ct).length - 41) % 256).toBe(0);
		const back = openPayload(ik, U, ID, 'connector_dek', 1, ct) as { dek: string; connector_id: string };
		expect(back.dek).toBe(dek);
		expect(back.connector_id).toBe('c_abc');
		expect(() => openPayload(ik, U, ID, 'note', 1, ct)).toThrow();
		expect(() => openPayload(ik, U, ID, 'connector_dek', 2, ct)).toThrow();
		expect(() => unwrapIk(uvk, U, ID, 'env', wrapped)).toThrow();
	});
	it('validates the payload', () => {
		const ok = { v: 1, label: 'connector Gmail', connector_id: 'c_abc', dek: vaultDek() };
		expect(() => validatePayload('connector_dek', ok)).not.toThrow();
		expect(() => validatePayload('connector_dek', { ...ok, dek: vaultDek().slice(0, 30) })).toThrow(/32 bytes/);
		expect(() => validatePayload('connector_dek', { ...ok, dek: newConnectorKey().replace(/[^=]/, '+') + '=' })).toThrow();
		expect(() => validatePayload('connector_dek', { ...ok, connector_id: '' })).toThrow(/connector id/);
		expect(() => validatePayload('connector_dek', { ...ok, label: 'bad/label' })).toThrow(/Names use/);
	});
	it('converts between the hub key format and the vault format without changing the bytes', () => {
		for (let n = 0; n < 50; n++) {
			const k = newConnectorKey();
			expect(validConnectorKey(k)).toBe(true);
			expect(isConnectorDek(k)).toBe(false); // standard padded base64 is not the vault format nodes accept
			const v = dekForVault(k);
			expect(isConnectorDek(v)).toBe(true);
			expect(b64d(v).length).toBe(32);
			expect(dekForHub(v)).toBe(k);
		}
	});
	it('finds the item for a connector and ignores broken ones', () => {
		const dek = vaultDek();
		const a = item('a', 'connector_dek', { v: 1, label: 'connector Gmail', connector_id: 'c_1', dek });
		const b = item('b', 'connector_dek', { v: 1, label: 'connector Slack', connector_id: 'c_2', dek: 'short' });
		const n = item('n', 'note', { v: 1, title: 'x', body: '', connector_id: 'c_1' });
		expect(findConnectorDek([n, b, a], 'c_1')).toBe(a);
		expect(findConnectorDek([n, a], 'c_9')).toBeNull();
		expect(dekOf(a)).toBe(dek);
		expect(dekOf(findConnectorDek([b], 'c_2'))).toBeNull();
		expect(dekOf(null)).toBeNull();
	});
	it('makes labels unique', () => {
		const first = item('a', 'connector_dek', { v: 1, label: 'connector Gmail', connector_id: 'c_1', dek: vaultDek() });
		expect(connectorDekPayload([first], 'c_3', 'Gmail', vaultDek()).label).toBe('connector Gmail (2)');
	});
});
