// @vitest-environment node
import { describe, it, expect, vi } from 'vitest';
import sodium from 'libsodium-wrappers';
import { mockNodeKeys, sealForNodes, sealableNodes } from '$lib/crypto/seal';
import type { SynusNode } from '$lib/api/types';

async function keypair() {
	await sodium.ready;
	const kp = sodium.crypto_box_keypair();
	return { ...kp, b64: sodium.to_base64(kp.publicKey, sodium.base64_variants.ORIGINAL) };
}
const open = (ct: string, kp: { publicKey: Uint8Array; privateKey: Uint8Array }) =>
	sodium.to_string(
		sodium.crypto_box_seal_open(sodium.from_base64(ct, sodium.base64_variants.ORIGINAL), kp.publicKey, kp.privateKey)
	);

describe('sealForNodes', () => {
	const SECRET = 'sk-ant-SUPER-SECRET-0123456789';

	it('produces exactly one ciphertext per node that opens to the plaintext', async () => {
		const a = await keypair();
		const b = await keypair();
		const out = await sealForNodes(SECRET, [
			{ id: 'n1', pubkey: a.b64 },
			{ id: 'n2', pubkey: b.b64 }
		]);
		expect(Object.keys(out).sort()).toEqual(['n1', 'n2']);
		expect(open(out.n1!, a)).toBe(SECRET);
		expect(open(out.n2!, b)).toBe(SECRET);
		// ciphertexts are independent (ephemeral keys) and node-bound
		expect(out.n1).not.toBe(out.n2);
		expect(() => open(out.n1!, b)).toThrow();
	});

	it('never embeds the plaintext in the output and is randomised per call', async () => {
		const a = await keypair();
		const one = await sealForNodes(SECRET, [{ id: 'n1', pubkey: a.b64 }]);
		const two = await sealForNodes(SECRET, [{ id: 'n1', pubkey: a.b64 }]);
		expect(JSON.stringify(one)).not.toContain(SECRET);
		expect(Buffer.from(one.n1!, 'base64').toString('latin1')).not.toContain(SECRET);
		expect(one.n1).not.toBe(two.n1);
		// sealed box overhead = 48 bytes
		expect(Buffer.from(one.n1!, 'base64').length).toBe(SECRET.length + sodium.crypto_box_SEALBYTES);
	});

	it('zeroes the plaintext buffer after sealing', async () => {
		await sodium.ready;
		const a = await keypair();
		const spy = vi.spyOn(sodium, 'from_string');
		await sealForNodes(SECRET, [{ id: 'n1', pubkey: a.b64 }]);
		const buf = spy.mock.results[0]!.value as Uint8Array;
		expect(buf.length).toBe(SECRET.length);
		expect(Array.from(buf).every((x) => x === 0)).toBe(true);
	});

	it('accepts url-safe / unpadded base64 public keys', async () => {
		const a = await keypair();
		const urlsafe = sodium.to_base64(a.publicKey, sodium.base64_variants.URLSAFE_NO_PADDING);
		const out = await sealForNodes('x', [{ id: 'n', pubkey: urlsafe }]);
		expect(open(out.n!, a)).toBe('x');
	});

	it('rejects empty node list and invalid public keys', async () => {
		await expect(sealForNodes(SECRET, [])).rejects.toThrow(/connect a server/i);
		await expect(sealForNodes(SECRET, [{ id: 'n', pubkey: 'AAAA' }])).rejects.toThrow(/invalid public key/i);
	});
});

describe('sealableNodes', () => {
	it('keeps only online, pinned nodes whose key still matches the pin', () => {
		const n = (id: string, status: string, pubkey: string) => ({ id, status, pubkey }) as unknown as SynusNode;
		const got = sealableNodes(
			[n('a', 'online', 'k'), n('b', 'offline', 'k'), n('c', 'online', ''), n('d', 'online', 'k')],
			{ a: 'k', b: 'k', c: 'k' }
		);
		// d is online with a key but was never pinned; b is offline; c has no key
		expect(got.map((x) => x.id)).toEqual(['a']);
	});
});

describe('mockNodeKeys', () => {
	it('is deterministic and round-trips', async () => {
		const k1 = await mockNodeKeys('seed');
		const k2 = await mockNodeKeys('seed');
		expect(k1.publicKeyB64).toBe(k2.publicKeyB64);
		const out = await sealForNodes('hello', [{ id: 'n', pubkey: k1.publicKeyB64 }]);
		expect(k2.open(out.n!)).toBe('hello');
	});
});
