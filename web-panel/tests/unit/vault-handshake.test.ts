// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { loadSodium } from '$lib/vault/sodium';
import { b64d, b64e, canonicalJson, utf8 } from '$lib/vault/encoding';
import { checkChallenge, runHandshake, type HandshakeBegin } from '$lib/vault/handshake';
import { createDevice, deviceMeta, forgetDevice, hasDevice, loadDeviceUvk, saveDeviceWrap, signWithDevice } from '$lib/vault/device';
import { deviceUnwrap, deviceWrap } from '$lib/vault/crypto';

await loadSodium();

const ORIGIN = 'https://hub.example.com';
const U = 'u_1';
const DEV = 'DDDDDDDDDDDDDDDDDDDDDD';

function challenge(over: Record<string, unknown> = {}): string {
	return canonicalJson({
		device_id: DEV,
		exp: 1760000030,
		hid: 'HHHHHHHHHHHHHHHHHHHHHH',
		iat: 1760000000,
		nonce: b64e(crypto.getRandomValues(new Uint8Array(32))),
		origin: ORIGIN,
		sid: b64e(crypto.getRandomValues(new Uint8Array(32))),
		user_id: U,
		v: 1,
		...over
	});
}

async function keypair() {
	return (await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])) as CryptoKeyPair;
}

describe('handshake: challenge checks', () => {
	const ok = { deviceId: DEV, origin: ORIGIN, handshakeId: 'HHHHHHHHHHHHHHHHHHHHHH', userId: U };
	it('accepts a well formed challenge', () => {
		expect(checkChallenge(challenge(), ok).hid).toBe('HHHHHHHHHHHHHHHHHHHHHH');
	});
	it('rejects wrong device, origin, version, lifetime, handshake id, user and junk', () => {
		expect(() => checkChallenge(challenge({ device_id: 'X'.repeat(22) }), ok)).toThrow(/different device/);
		expect(() => checkChallenge(challenge({ origin: 'https://evil.example' }), ok)).toThrow(/different site/);
		expect(() => checkChallenge(challenge({ v: 2 }), ok)).toThrow();
		expect(() => checkChallenge(challenge({ exp: 1760000031 }), ok)).toThrow(/lifetime/);
		expect(() => checkChallenge(challenge({ exp: 1760000000 }), ok)).toThrow(/lifetime/);
		expect(() => checkChallenge(challenge({ hid: 'Z'.repeat(22) }), ok)).toThrow(/different handshake/);
		expect(() => checkChallenge(challenge({ user_id: 'u_2' }), ok)).toThrow(/different account/);
		expect(() => checkChallenge('not json', ok)).toThrow();
	});
});

describe('handshake: signing', () => {
	it('signs the EXACT challenge bytes with ECDSA P-256/SHA-256, raw r||s (64 bytes), URL-safe base64', async () => {
		const kp = await keypair();
		const ch = challenge();
		let sent: { handshake_id: string; device_id: string; sig: string } | null = null;
		const begin: HandshakeBegin = { handshake_id: 'HHHHHHHHHHHHHHHHHHHHHH', challenge: ch, expires_at: 1760000030, strict: false, passkey_request: null };
		const signed: Uint8Array[] = [];
		const r = await runHandshake(DEV, {
			origin: ORIGIN,
			userId: U,
			begin: async () => begin,
			sign: async (d) => {
				signed.push(d);
				return new Uint8Array(await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, kp.privateKey, d as BufferSource));
			},
			complete: async (b) => {
				sent = b as typeof sent;
				return { open_until: 1760000600, lock_state: 'ok', device_id: DEV };
			}
		});
		expect(r.open_until).toBe(1760000600);
		expect(signed[0]).toEqual(utf8(ch));
		expect(sent!.handshake_id).toBe('HHHHHHHHHHHHHHHHHHHHHH');
		expect(sent!.device_id).toBe(DEV);
		expect(sent!.sig).toMatch(/^[A-Za-z0-9_-]+$/);
		const sig = b64d(sent!.sig);
		expect(sig.length).toBe(64);
		// the hub verifies over the stored challenge bytes with the SPKI it registered
		const spki = await crypto.subtle.exportKey('spki', kp.publicKey);
		expect(spki.byteLength).toBe(91);
		const pub = await crypto.subtle.importKey('spki', spki, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
		expect(await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, pub, sig as BufferSource, utf8(ch) as BufferSource)).toBe(true);
		// different bytes (even whitespace) do not verify
		expect(await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, pub, sig as BufferSource, utf8(ch + ' ') as BufferSource)).toBe(false);
	});

	it('refuses to sign a challenge for another origin and never calls complete', async () => {
		let completed = false;
		await expect(
			runHandshake(DEV, {
				origin: ORIGIN,
				userId: U,
				begin: async () => ({ handshake_id: 'HHHHHHHHHHHHHHHHHHHHHH', challenge: challenge({ origin: 'https://evil.example' }), expires_at: 1, strict: false, passkey_request: null }),
				sign: async () => new Uint8Array(64),
				complete: async () => {
					completed = true;
					return { open_until: 0, lock_state: 'ok', device_id: DEV };
				}
			})
		).rejects.toThrow(/different site/);
		expect(completed).toBe(false);
	});

	it('strict mode needs a passkey assertion over SHA-256(challenge bytes)', async () => {
		const ch = challenge();
		const begin: HandshakeBegin = { handshake_id: 'HHHHHHHHHHHHHHHHHHHHHH', challenge: ch, expires_at: 1, strict: true, passkey_request: { allowCredentials: [] } };
		const base = {
			origin: ORIGIN,
			userId: U,
			begin: async () => begin,
			sign: async () => new Uint8Array(64),
			complete: async (b: { passkey_assertion?: unknown }) => ({ open_until: 9, lock_state: 'ok', device_id: DEV, got: b.passkey_assertion })
		};
		await expect(runHandshake(DEV, base)).rejects.toThrow(/passkey/);
		let hash: Uint8Array | null = null;
		await runHandshake(DEV, {
			...base,
			passkey: async (_req, c) => {
				hash = c;
				return { id: 'x' };
			}
		});
		expect(hash).toEqual(new Uint8Array(await crypto.subtle.digest('SHA-256', utf8(ch) as BufferSource)));
	});
});

describe('device key (IndexedDB, non-extractable)', () => {
	it('creates keys, wraps UVK with AES-GCM bound to user+device, signs, and can be forgotten', async () => {
		await forgetDevice(U);
		expect(await hasDevice(U)).toBe(false);
		const dev = await createDevice(U);
		expect(b64d(dev.pub_spki).length).toBe(91);
		expect((await deviceMeta(U))?.device_id).toBe(dev.device_id);
		expect(await hasDevice(U)).toBe(true);
		const uvk = crypto.getRandomValues(new Uint8Array(32));
		await saveDeviceWrap(U, uvk);
		expect(await loadDeviceUvk(U)).toEqual(uvk);
		// the stored wrap is iv(12)||ct||tag(16)
		const wrapped = await deviceWrap(dev.aes, U, dev.device_id, uvk);
		expect(wrapped.length).toBe(12 + 32 + 16);
		// wrong user / device id in AAD fails
		await expect(deviceUnwrap(dev.aes, 'u_2', dev.device_id, wrapped)).rejects.toThrow();
		await expect(deviceUnwrap(dev.aes, U, 'OTHER', wrapped)).rejects.toThrow();
		expect(await deviceUnwrap(dev.aes, U, dev.device_id, wrapped)).toEqual(uvk);
		const sig = await signWithDevice(U, utf8('hello'));
		expect(sig.length).toBe(64);
		expect(dev.aes.extractable).toBe(false);
		await forgetDevice(U);
		expect(await hasDevice(U)).toBe(false);
		expect(await loadDeviceUvk(U)).toBeNull();
	});
});
