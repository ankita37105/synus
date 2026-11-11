// @vitest-environment node
// Sealed envelope v1, node key pinning and fingerprints (see docs/SYNUS-API.md).
import { createHash } from 'node:crypto';
import { describe, it, expect, vi } from 'vitest';
import sodium from 'libsodium-wrappers';
import {
	buildEnvelope,
	isValidSecretId,
	newSecretId,
	normFingerprint,
	pinState,
	pubkeyFingerprint,
	sealEnvelope,
	sealableNodes,
	type Envelope
} from '$lib/crypto/seal';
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
const node = (id: string, pubkey: string, status = 'online') =>
	({ id, name: `Node ${id}`, pubkey, status }) as unknown as SynusNode;

const modelMeta = { provider: 'custom', base_url: 'https://llm.example.com/v1', default_model: 'my-model' } as const;

describe('newSecretId', () => {
	it('is 22 base64url chars, valid for the hub, and random', () => {
		const ids = new Set(Array.from({ length: 200 }, () => newSecretId()));
		expect(ids.size).toBe(200);
		for (const id of ids) {
			expect(id).toMatch(/^[A-Za-z0-9_-]{22}$/);
			expect(isValidSecretId(id)).toBe(true);
		}
	});
	it('isValidSecretId matches ^[A-Za-z0-9_-]{1,64}$', () => {
		expect(isValidSecretId('a'.repeat(64))).toBe(true);
		expect(isValidSecretId('a'.repeat(65))).toBe(false);
		expect(isValidSecretId('')).toBe(false);
		expect(isValidSecretId('has space')).toBe(false);
		expect(isValidSecretId('a/b')).toBe(false);
	});
});

describe('buildEnvelope', () => {
	it('model envelope carries v/id/kind/provider/base_url/default_model/value/ts', () => {
		const e = buildEnvelope({ id: 'abc_DEF-123', label: 'My LLM', kind: 'model', meta: modelMeta, value: 'sk-test', ts: 1700000000 });
		expect(e).toEqual({
			v: 1,
			id: 'abc_DEF-123',
			kind: 'model',
			label: 'My LLM',
			provider: 'custom',
			base_url: 'https://llm.example.com/v1',
			default_model: 'my-model',
			value: 'sk-test',
			ts: 1700000000
		});
	});
	it('omits optional model fields that are not set', () => {
		const e = buildEnvelope({ id: 'x', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'k' });
		expect('base_url' in e).toBe(false);
		expect('default_model' in e).toBe(false);
		expect(e.provider).toBe('openai');
	});
	it('env envelope carries site_url and the {username,password,extra} value, not the note', () => {
		const e = buildEnvelope({
			id: 'x',
			label: 'GitHub',
			kind: 'env',
			meta: { site_url: 'https://github.com', note: 'only for releases' },
			value: { username: 'u', password: 'p', extra: '' }
		});
		expect(e.kind).toBe('env');
		expect(e.label).toBe('GitHub');
		expect(e.site_url).toBe('https://github.com');
		expect(e.value).toEqual({ username: 'u', password: 'p', extra: '' });
		expect('note' in e).toBe(false);
	});
	it('ts defaults to now in unix SECONDS', () => {
		const before = Math.floor(Date.now() / 1000);
		const e = buildEnvelope({ id: 'x', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'k' });
		expect(e.ts).toBeGreaterThanOrEqual(before);
		expect(e.ts).toBeLessThan(before + 5);
	});
	it('rejects an invalid id', () => {
		expect(() => buildEnvelope({ id: 'bad id!', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'k' })).toThrow();
	});
});

describe('pinning', () => {
	it('pinState: none / unverified / pinned / mismatch', () => {
		expect(pinState({ id: 'n', pubkey: '' }, {})).toBe('none');
		expect(pinState({ id: 'n', pubkey: 'K1' }, {})).toBe('unverified');
		expect(pinState({ id: 'n', pubkey: 'K1' }, { n: 'K1' })).toBe('pinned');
		expect(pinState({ id: 'n', pubkey: 'K2' }, { n: 'K1' })).toBe('mismatch');
		expect(pinState({ id: 'n', pubkey: 'K1' }, { other: 'K1' })).toBe('unverified');
	});

	it('sealEnvelope seals to a pinned node and the envelope opens to the exact JSON', async () => {
		const kp = await keypair();
		const env = buildEnvelope({ id: 'sec1', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'sk-live', ts: 1700000000 });
		const out = await sealEnvelope(env, [node('n1', kp.b64)], { n1: kp.b64 });
		const opened = JSON.parse(open(out.n1!, kp)) as Envelope;
		expect(opened).toEqual(env);
		expect(JSON.stringify(out)).not.toContain('sk-live');
	});

	it('BLOCKS sealing when the hub reports a different key than the pinned one', async () => {
		const real = await keypair();
		const attacker = await keypair();
		const env = buildEnvelope({ id: 'sec1', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'sk-live' });
		await expect(sealEnvelope(env, [node('n1', attacker.b64)], { n1: real.b64 })).rejects.toThrow(/changed/i);
	});

	it('BLOCKS sealing to a node that was never pinned (or has no key)', async () => {
		const kp = await keypair();
		const env = buildEnvelope({ id: 'sec1', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'sk-live' });
		await expect(sealEnvelope(env, [node('n1', kp.b64)], {})).rejects.toThrow(/verify/i);
		await expect(sealEnvelope(env, [node('n1', '')], { n1: kp.b64 })).rejects.toThrow(/verify/i);
		await expect(sealEnvelope(env, [], {})).rejects.toThrow();
	});

	it('one bad node blocks the whole batch: nothing is sealed to the good node either', async () => {
		const good = await keypair();
		const real = await keypair();
		const attacker = await keypair();
		const spy = vi.spyOn(sodium, 'crypto_box_seal');
		const env = buildEnvelope({ id: 'sec1', label: 'L', kind: 'model', meta: { provider: 'openai' }, value: 'sk-live' });
		await expect(
			sealEnvelope(env, [node('good', good.b64), node('bad', attacker.b64)], { good: good.b64, bad: real.b64 })
		).rejects.toThrow();
		expect(spy).not.toHaveBeenCalled();
	});

	it('sealableNodes excludes mismatched, unverified and offline nodes', () => {
		const nodes = [node('ok', 'K'), node('changed', 'K2'), node('new', 'K'), node('off', 'K', 'offline')];
		expect(sealableNodes(nodes, { ok: 'K', changed: 'K1', off: 'K' }).map((n) => n.id)).toEqual(['ok']);
	});
});

describe('pubkeyFingerprint', () => {
	// independent reimplementation: SHA-256 of the raw key, first 20 bytes, RFC4648 base32, groups of 4
	function reference(raw: Buffer): string {
		const digest = createHash('sha256').update(raw).digest().subarray(0, 20);
		const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
		let bits = '';
		for (const b of digest) bits += b.toString(2).padStart(8, '0');
		let out = '';
		for (let i = 0; i < bits.length; i += 5) out += alphabet[parseInt(bits.slice(i, i + 5), 2)];
		return out.match(/.{4}/g)!.join(' ');
	}

	it('matches the documented algorithm (sha256, first 20 bytes, base32, groups of 4)', async () => {
		const kp = await keypair();
		const fp = await pubkeyFingerprint(kp.b64);
		expect(fp).toBe(reference(Buffer.from(kp.publicKey)));
		expect(fp).toMatch(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/);
	});
	it('known vector: 32 zero bytes', async () => {
		const zero = Buffer.alloc(32).toString('base64');
		expect(await pubkeyFingerprint(zero)).toBe(reference(Buffer.alloc(32)));
	});
	it('normFingerprint ignores case, spaces and dashes', () => {
		expect(normFingerprint('abcd-efgh ijkl')).toBe('ABCDEFGHIJKL');
	});
	it('rejects a malformed key', async () => {
		await expect(pubkeyFingerprint('AAAA')).rejects.toThrow(/invalid public key/i);
	});
});
