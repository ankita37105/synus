import { describe, it, expect } from 'vitest';
import { describeUse, newConnectorKey, unlockLeft, validConnectorKey } from '$lib/util/connectors';

// 2026-11-13 14:02 local time, as unix seconds
const at = Math.floor(new Date(2026, 10, 13, 14, 2).getTime() / 1000);
const now = new Date(2026, 10, 13, 15, 0).getTime();

describe('connector activity sentences', () => {
	it('names the server, tool and time', () => {
		const s = describeUse({ at, connector_id: 'c1', connector: 'Gmail', node_id: 'n1', node_name: 'vps-3', tool: 'send_email', purpose: 'mcp_call', ok: true }, now);
		expect(s).toBe('Gmail used by server vps-3 for send_email at 14:02');
	});
	it('says the cloud agent when no server was involved', () => {
		const s = describeUse({ at, connector_id: 'c1', connector_type: 'google', node_id: '', tool: 'gmail_search', purpose: 'mcp_call', ok: true }, now);
		expect(s).toBe('Google used by your cloud agent for gmail_search at 14:02');
	});
	it('marks blocked, locked and failed uses', () => {
		const base = { at, connector_id: 'c1', connector: 'Gmail', node_id: 'n1', tool: 'x', purpose: 'mcp_call', ok: false };
		expect(describeUse({ ...base, code: 'purpose_denied' }, now)).toMatch(/\(blocked\)$/);
		expect(describeUse({ ...base, code: 'lease_missing' }, now)).toMatch(/\(locked\)$/);
		expect(describeUse({ ...base, code: 'provider_error' }, now)).toMatch(/\(failed\)$/);
	});
	it('describes management rows', () => {
		expect(describeUse({ at, connector_id: 'c1', connector: 'Gmail', node_id: '', tool: 'browser', purpose: 'lease_put', ok: true }, now)).toBe('Gmail unlocked from browser at 14:02');
		expect(describeUse({ at, connector_id: 'c1', connector: 'Gmail', node_id: '', tool: '', purpose: 'lease_drop', ok: true }, now)).toBe('Gmail locked at 14:02');
	});
});

describe('private mode helpers', () => {
	it('makes valid 32 byte keys, all different', () => {
		const a = newConnectorKey();
		expect(validConnectorKey(a)).toBe(true);
		expect(a).not.toBe(newConnectorKey());
	});
	it('rejects anything else', () => {
		expect(validConnectorKey('')).toBe(false);
		expect(validConnectorKey('not base64!!')).toBe(false);
		expect(validConnectorKey(btoa('short'))).toBe(false);
	});
	it('shows the remaining unlock time', () => {
		const n = 1_700_000_000_000;
		expect(unlockLeft(undefined, n)).toBe('');
		expect(unlockLeft(0, n)).toBe('');
		expect(unlockLeft(n / 1000 - 5, n)).toBe('');
		expect(unlockLeft(n / 1000 + 600, n)).toBe('10 min');
		expect(unlockLeft(n / 1000 + 30, n)).toBe('30s');
	});
});
