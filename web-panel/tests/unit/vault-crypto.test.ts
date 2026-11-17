// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { loadSodium, sodiumNow } from '$lib/vault/sodium';
import { b64d, b64e, canonicalJson, crockfordDecode, crockfordEncode, normOrigin, utf8 } from '$lib/vault/encoding';
import {
	AAD,
	ARGON,
	blindSite,
	buildRoster,
	checkPassphraseParams,
	createPasskeyWrap,
	createPassphraseWrap,
	createRecoveryWrap,
	deriveKeys,
	formatRecoveryCode,
	grantMessage,
	recoverMessage,
	signGrantSealedIk,
	signRecoverFrame,
	hkdf,
	openB64,
	openBlob,
	openInbox,
	openPayload,
	parseRecoveryCode,
	parseRoster,
	passkeyWrapKey,
	passphraseWrapKey,
	recoveryWrapKey,
	sealBlob,
	sealB64,
	sealInboxMessage,
	sealIkForNode,
	sealPayload,
	signRoster,
	stepupSig,
	unwrapIk,
	unwrapPasskey,
	unwrapPassphrase,
	unwrapRecovery,
	verifyRoster,
	vaultFingerprint,
	wrapIk,
	newIk,
	newUvk,
	validatePayload,
	type Keywrap,
	type PassphraseParams
} from '$lib/vault/crypto';
import { argon2idDirect } from '$lib/vault/kdf';
import { signTrust, trustMessage, verifyTrust, withVaultFp } from '$lib/vault/trust';

const seq = (start: number, n: number) => Uint8Array.from({ length: n }, (_, i) => start + i);
const hex = (b: Uint8Array) => sodiumNow().to_hex(b);

const U = 'u_test';
const I = 'AAAAAAAAAAAAAAAAAAAAAA';
const WRAP_ID = 'BBBBBBBBBBBBBBBBBBBBBB';
const RECOVER_ID = 'CCCCCCCCCCCCCCCCCCCCCC';
const uvk = seq(0x00, 32);
const ik = seq(0x20, 32);
const nonce = seq(0x40, 24);
const salt = seq(0x60, 16);
const prf = seq(0x80, 32);
const recoveryRaw = seq(0xa0, 20);
const nodeSeed = seq(0xc0, 32);
const TEST_PARAMS = (): PassphraseParams => ({ alg: 'argon2id13', opslimit: 2, memlimit: 67108864, salt: b64e(salt) });
// the test floor is also the production floor: use the cheap Argon2id (main thread, no worker)
const kdf = argon2idDirect;

await loadSodium();

describe('encoding', () => {
	it('rejects non URL-safe or padded base64', () => {
		expect(() => b64d('ab+d')).toThrow();
		expect(() => b64d('ab/d')).toThrow();
		expect(() => b64d('abcd==')).toThrow();
		expect(() => b64d('abc=')).toThrow();
		expect(() => b64d('a')).toThrow();
		// non-canonical trailing bits
		expect(() => b64d('AB')).toThrow();
		expect(b64d('AA')).toEqual(Uint8Array.of(0));
		expect(b64e(Uint8Array.of(0xfb, 0xff))).toBe('-_8');
	});
	it('normOrigin', () => {
		expect(normOrigin('https://Shop.Example:443/login?x=1')).toBe('https://shop.example');
		expect(normOrigin('https://shop.example:8443/a#b')).toBe('https://shop.example:8443');
		expect(normOrigin('http://localhost:80/x')).toBe('http://localhost');
		expect(normOrigin('http://127.0.0.1:3000')).toBe('http://127.0.0.1:3000');
		expect(normOrigin('https://BÜCHER.example')).toBe('https://xn--bcher-kva.example');
		expect(() => normOrigin('http://shop.example')).toThrow();
		expect(() => normOrigin('ftp://x.example')).toThrow();
		expect(() => normOrigin('not a url')).toThrow();
	});
	it('canonical JSON sorts keys bytewise, has no whitespace and rejects floats', () => {
		expect(canonicalJson({ b: 1, a: { d: [3, 2], c: 'x' } })).toBe('{"a":{"c":"x","d":[3,2]},"b":1}');
		expect(() => canonicalJson({ a: 1.5 })).toThrow();
	});
	it('Crockford base32 round trip', () => {
		expect(crockfordEncode(recoveryRaw)).toHaveLength(32);
		expect(crockfordDecode(crockfordEncode(recoveryRaw))).toEqual(recoveryRaw);
	});
});

describe('hkdf', () => {
	it('matches WebCrypto HKDF-SHA256 with empty salt', async () => {
		for (const [ikm, info] of [
			[uvk, 'pv-sign-v1'],
			[recoveryRaw, 'pv-recovery-v1'],
			[prf, 'pv-passkey-v1|Y3JlZC1pZA']
		] as const) {
			const key = await crypto.subtle.importKey('raw', ikm as BufferSource, 'HKDF', false, ['deriveBits']);
			const out = new Uint8Array(await crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array(0), info: utf8(info) as BufferSource }, key, 256));
			expect(hkdf(ikm, info)).toEqual(out);
		}
	});
});

describe('blob format and AAD', () => {
	it('round-trips and has the 0x01 || nonce || ct layout', () => {
		const blob = sealBlob(ik, utf8('hello'), 'aad', nonce);
		expect(blob[0]).toBe(1);
		expect(blob.slice(1, 25)).toEqual(nonce);
		expect(blob.length).toBe(1 + 24 + 5 + 16);
		expect(new TextDecoder().decode(openBlob(ik, blob, 'aad'))).toBe('hello');
	});
	it('rejects wrong AAD, flipped version byte, truncation, tampering and wrong key', () => {
		const blob = sealBlob(ik, utf8('hello'), 'aad');
		expect(() => openBlob(ik, blob, 'aae')).toThrow();
		const v2 = blob.slice();
		v2[0] = 2;
		expect(() => openBlob(ik, v2, 'aad')).toThrow(/newer version/);
		expect(() => openBlob(ik, blob.slice(0, 40), 'aad')).toThrow();
		const t = blob.slice();
		t[t.length - 1]! ^= 1;
		expect(() => openBlob(ik, t, 'aad')).toThrow();
		expect(() => openBlob(uvk, blob, 'aad')).toThrow();
	});
	it('each AAD field is bound (item payload)', () => {
		const ct = sealB64(ik, utf8('x'), AAD.item(U, I, 'login', 3));
		expect(openB64(ik, ct, AAD.item(U, I, 'login', 3))).toEqual(utf8('x'));
		for (const bad of [AAD.item('u_x', I, 'login', 3), AAD.item(U, 'BBBBBBBBBBBBBBBBBBBBBB', 'login', 3), AAD.item(U, I, 'env', 3), AAD.item(U, I, 'login', 4)])
			expect(() => openB64(ik, ct, bad)).toThrow();
	});
	it('AAD strings follow the spec table', () => {
		expect(AAD.item('U', 'I', 'T', 3)).toBe('pv1|item|U|I|T|3');
		expect(AAD.ik('U', 'I', 'T')).toBe('pv1|ik|U|I|T');
		expect(AAD.uvk('U', 'passphrase', 'W')).toBe('pv1|uvk|U|passphrase|W');
		expect(AAD.dev('U', 'D')).toBe('pv1|dev|U|D');
		expect(AAD.node('U', 'I', 2)).toBe('pv1|node|U|I|2');
	});
});

describe('wraps', () => {
	it('passphrase wrap round trips (NFKC) and rejects wrong passphrase / wrong user / wrong wrap id', async () => {
		const w = (await createPassphraseWrap(U, uvk, 'correct horse battery staple', { id: WRAP_ID, params: TEST_PARAMS(), kdf })) as Keywrap;
		expect(await unwrapPassphrase(U, w, 'correct horse battery staple', kdf)).toEqual(uvk);
		await expect(unwrapPassphrase(U, w, 'correct horse battery stapleX', kdf)).rejects.toThrow(/not right/);
		await expect(unwrapPassphrase('u_other', w, 'correct horse battery staple', kdf)).rejects.toThrow();
		await expect(unwrapPassphrase(U, { ...w, id: 'CCCCCCCCCCCCCCCCCCCCCC' }, 'correct horse battery staple', kdf)).rejects.toThrow();
		// NFKC: fullwidth letters normalise to ASCII
		const w2 = (await createPassphraseWrap(U, uvk, 'ｃorrect horse battery staple', { id: WRAP_ID, params: TEST_PARAMS(), kdf })) as Keywrap;
		expect(await unwrapPassphrase(U, w2, 'correct horse battery staple', kdf)).toEqual(uvk);
	});
	it('enforces the passphrase minimum', async () => {
		await expect(createPassphraseWrap(U, uvk, 'short one', { params: TEST_PARAMS(), kdf })).rejects.toThrow(/at least 12/);
	});
	it('rejects Argon2 params below the floor (create and unwrap), wrong alg and wrong salt length', async () => {
		const ok = TEST_PARAMS();
		expect(checkPassphraseParams(ok)).toEqual(ok);
		for (const bad of [
			{ ...ok, memlimit: ARGON.floor.memlimit - 1 },
			{ ...ok, opslimit: 1 },
			{ ...ok, alg: 'argon2i13' },
			{ ...ok, salt: b64e(seq(0, 15)) },
			{ ...ok, salt: 'AA+/' },
			{ ...ok, opslimit: 2.5 },
			null
		])
			expect(() => checkPassphraseParams(bad)).toThrow(/too weak/);
		await expect(createPassphraseWrap(U, uvk, 'correct horse battery staple', { params: { ...ok, memlimit: 1 << 20 }, kdf })).rejects.toThrow(/too weak/);
		const w = (await createPassphraseWrap(U, uvk, 'correct horse battery staple', { id: WRAP_ID, params: ok, kdf })) as Keywrap;
		// a hostile hub serves weakened params
		await expect(unwrapPassphrase(U, { ...w, params: { ...w.params, opslimit: 1 } }, 'correct horse battery staple', kdf)).rejects.toThrow(/too weak/);
	});
	it('passkey wrap round trips and is bound to the credential id', () => {
		const w = createPasskeyWrap(U, uvk, prf, 'Y3JlZC1pZA', seq(0x10, 32), WRAP_ID) as Keywrap;
		expect(w.params).toEqual({ cred_id: 'Y3JlZC1pZA', prf_salt: b64e(seq(0x10, 32)) });
		expect(unwrapPasskey(U, w, prf)).toEqual(uvk);
		expect(() => unwrapPasskey(U, w, seq(0x81, 32))).toThrow();
		expect(() => unwrapPasskey(U, { ...w, params: { ...w.params, cred_id: 'other' } }, prf)).toThrow();
		expect(() => createPasskeyWrap(U, uvk, prf, 'x', seq(0, 31))).toThrow();
	});
	it('recovery code format, normalisation and wrap round trip', () => {
		const code = formatRecoveryCode(recoveryRaw);
		expect(code).toMatch(/^([0-9A-HJKMNP-TV-Z]{4}-){7}[0-9A-HJKMNP-TV-Z]{4}$/);
		expect(parseRecoveryCode(code)).toEqual(recoveryRaw);
		expect(parseRecoveryCode(code.toLowerCase().replace(/-/g, ' '))).toEqual(recoveryRaw);
		// I,L -> 1, O -> 0
		expect(parseRecoveryCode(code.replace(/1/g, 'l').replace(/0/g, 'o'))).toEqual(recoveryRaw);
		expect(() => parseRecoveryCode(code + 'A')).toThrow();
		expect(() => parseRecoveryCode(code.replace(/^./, 'U'))).toThrow();
		const w = createRecoveryWrap(U, uvk, recoveryRaw, WRAP_ID) as Keywrap;
		expect(w.params).toEqual({});
		expect(unwrapRecovery(U, w, recoveryRaw)).toEqual(uvk);
		expect(() => unwrapRecovery(U, w, seq(1, 20))).toThrow(/not right/);
	});
});

describe('items', () => {
	const login = {
		v: 1 as const,
		label: 'Shop',
		url: 'https://shop.example/login',
		origins: ['https://shop.example'],
		username: 'bob',
		password: 'pw',
		totp_secret: 'JBSWY3DPEHPK3PXP',
		allowed_hosts: ['shop.example', '*.shop.example'],
		notes: '',
		scope: 'all' as const
	};
	const cases: [string, Record<string, unknown>][] = [
		['login', login],
		['env', { v: 1, label: 'OpenAI', name: 'OPENAI_API_KEY', value: 'sk-1', allowed_hosts: ['api.openai.com'], notes: '', extra_field: { keep: true } }],
		['note', { v: 1, title: 'Wifi', body: 'hunter2' }],
		['session', { v: 1, label: 'Shop session', origin: 'https://shop.example', storage_state: { cookies: [{ name: 'a' }], origins: [] }, captured_at: 1760000000, node_id: 'n_abc' }],
		['connector_dek', { v: 1, label: 'Gmail', connector_id: 'c_abc', dek: b64e(seq(0, 32)) }]
	];
	for (const [type, payload] of cases)
		it(`encrypts and decrypts ${type} (padded to 256, unknown fields preserved)`, () => {
			const id = 'DDDDDDDDDDDDDDDDDDDDDD';
			const ct = sealPayload(ik, U, id, type as never, 1, payload);
			// padded plaintext: ciphertext length is 1+24+16 + a multiple of 256
			expect((b64d(ct).length - 41) % 256).toBe(0);
			expect(openPayload(ik, U, id, type as never, 1, ct)).toEqual(payload);
			expect(() => openPayload(ik, U, id, type as never, 2, ct)).toThrow(); // stale version replay
			expect(() => openPayload(ik, U, 'EEEEEEEEEEEEEEEEEEEEEE', type as never, 1, ct)).toThrow(); // swapped item
		});
	it('wraps and unwraps item keys bound to user, id and type', () => {
		const w = wrapIk(uvk, U, I, 'login', ik);
		expect(b64d(w).length).toBe(73);
		expect(unwrapIk(uvk, U, I, 'login', w)).toEqual(ik);
		expect(() => unwrapIk(uvk, U, I, 'env', w)).toThrow();
		expect(() => unwrapIk(uvk, 'u_x', I, 'login', w)).toThrow();
	});
	it('validates payloads', () => {
		expect(() => validatePayload('env', { v: 1, label: 'x', name: '1BAD', value: 'v' })).toThrow(/variable name/);
		expect(() => validatePayload('env', { v: 1, label: 'bad/label', name: 'OK', value: 'v' })).toThrow(/Names use/);
		expect(() => validatePayload('login', { v: 1, label: 'x', origins: ['https://Shop.example'] })).toThrow();
		expect(() => validatePayload('env', { v: 1, label: 'x', name: 'OK', value: 'v', allowed_hosts: ['Bad Host'] })).toThrow();
		expect(() => validatePayload('env', { v: 2, label: 'x', name: 'OK', value: 'v' })).toThrow(/newer version/);
	});
	it('derives sign, inbox and blind keys deterministically from the UVK', () => {
		const a = deriveKeys(uvk);
		const b = deriveKeys(uvk);
		expect(a.signPub).toEqual(b.signPub);
		expect(a.inboxPub).toEqual(b.inboxPub);
		expect(a.blind).toEqual(b.blind);
		expect(deriveKeys(newUvk()).signPub).not.toEqual(a.signPub);
		expect(blindSite(a.blind, 'https://Shop.Example:443/x')).toBe(blindSite(a.blind, 'https://shop.example'));
		expect(blindSite(a.blind, 'https://shop.example')).not.toBe(blindSite(a.blind, 'https://other.example'));
	});
	it('sealed_ik opens with the node X25519 key (round trip)', () => {
		const s = sodiumNow();
		const kp = s.crypto_box_seed_keypair(nodeSeed);
		const sealed = sealIkForNode(ik, b64e(kp.publicKey));
		expect(s.crypto_box_seal_open(b64d(sealed), kp.publicKey, kp.privateKey)).toEqual(ik);
		expect(() => sealIkForNode(ik, b64e(seq(0, 31)))).toThrow();
		void newIk;
	});
});

describe('roster', () => {
	const k = () => deriveKeys(uvk);
	const nodeKp = () => sodiumNow().crypto_box_seed_keypair(nodeSeed);
	const mk = async (ts: number, extra: string[] = []) => {
		const pub = b64e(nodeKp().publicKey);
		const nodes = [{ id: 'n_1', fp: await vaultFingerprint(pub), pub_b64: pub }, ...extra.map((id) => ({ id, fp: 'AAAA', pub_b64: pub }))];
		return buildRoster({ userId: U, ts, inboxPub: k().inboxPub, nodes });
	};
	it('is canonical (sorted keys, nodes sorted by id) and signature verifies over "pv1|roster|" prefix', async () => {
		const c = await mk(1760000000, ['n_0']);
		expect(c.startsWith('{"inbox_pub":"')).toBe(true);
		expect(c).not.toMatch(/\s/);
		expect(parseRoster(c).nodes.map((n) => n.id)).toEqual(['n_0', 'n_1']);
		const sig = signRoster(c, k().signSecret);
		expect(b64d(sig).length).toBe(64);
		expect(verifyRoster(c, sig, b64e(k().signPub))).toBe(true);
		// verified over exact bytes: re-serialised JSON (even if equivalent) must fail
		expect(verifyRoster(JSON.stringify(JSON.parse(c), null, 1), sig, b64e(k().signPub))).toBe(false);
		// tamper
		expect(verifyRoster(c.replace('n_1', 'n_9'), sig, b64e(k().signPub))).toBe(false);
		expect(verifyRoster(c, sig, b64e(deriveKeys(newUvk()).signPub))).toBe(false);
		// without the domain prefix the raw signature does not verify
		const raw = sodiumNow().crypto_sign_detached(utf8(c), k().signSecret);
		expect(verifyRoster(c, b64e(raw), b64e(k().signPub))).toBe(false);
	});
	it('rejects non canonical (unsorted keys) rosters on parse', () => {
		expect(() => parseRoster('{"v":1,"user_id":"u","ts":1,"nodes":[],"inbox_pub":"x"}')).toThrow(/canonical/);
	});
	it('ts rollback is detectable: later rosters carry a strictly larger ts', async () => {
		const a = parseRoster(await mk(100));
		const b = parseRoster(await mk(101));
		expect(b.ts).toBeGreaterThan(a.ts);
	});
});

describe('inbox', () => {
	it('opens a message sealed to the inbox key and rejects other keys / garbage', () => {
		const keys = deriveKeys(uvk);
		const msg = { type: 'save_login', payload: { origin: 'https://shop.example', username: 'bob', password: 'pw' }, node_id: 'n_1', ts: 1760000000 };
		const sealed = sealInboxMessage(keys.inboxPub, msg);
		expect(openInbox(keys.inboxPub, keys.inboxSecret, sealed)).toEqual(msg);
		const other = deriveKeys(newUvk());
		expect(() => openInbox(other.inboxPub, other.inboxSecret, sealed)).toThrow();
		expect(() => openInbox(keys.inboxPub, keys.inboxSecret, 'AAAA')).toThrow();
		expect(() => openInbox(keys.inboxPub, keys.inboxSecret, sealed + '=')).toThrow();
	});
});

describe('step-up proof', () => {
	it('signs "pv1|stepup|" || nonce and verifies with sign_pub', () => {
		const keys = deriveKeys(uvk);
		const nonce32 = b64e(seq(7, 32));
		const sig = stepupSig(nonce32, keys.signSecret);
		const s = sodiumNow();
		expect(s.crypto_sign_verify_detached(b64d(sig), new Uint8Array([...utf8('pv1|stepup|'), ...b64d(nonce32)]), keys.signPub)).toBe(true);
		expect(s.crypto_sign_verify_detached(b64d(sig), new Uint8Array([...utf8('pv1|stepup|'), ...seq(8, 32)]), keys.signPub)).toBe(false);
	});
});

// ---------- test vectors (docs/specs/pvault-vectors.json) ----------

const VECTORS = resolve(__dirname, '../../../docs/specs/pvault-vectors.json');

async function compute() {
	const s = sodiumNow();
	const keys = deriveKeys(uvk);
	const payload = '{"v":1,"name":"K","value":"V","notes":""}';
	const padded = s.pad(utf8(payload), 256);
	const itemBlob = sealBlob(ik, padded, AAD.item(U, I, 'login', 3), nonce);
	const wrappedIk = sealBlob(uvk, ik, AAD.ik(U, I, 'login'), nonce);
	const params = TEST_PARAMS();
	const ppKey = await passphraseWrapKey('correct horse battery staple', params, kdf);
	const ppWrap = sealBlob(ppKey, uvk, AAD.uvk(U, 'passphrase', WRAP_ID), nonce);
	const pkKey = passkeyWrapKey(prf, 'Y3JlZC1pZA');
	const rcKey = recoveryWrapKey(recoveryRaw);
	const nodeKp = s.crypto_box_seed_keypair(nodeSeed);
	const nodePub = b64e(nodeKp.publicKey);
	const sealedIk = seq(0x10, 80);
	const sealedReq = seq(0x30, 96);
	const gSealed = signGrantSealedIk(keys.signSecret, U, I, 'login', 3, 'n_1', b64e(itemBlob), b64e(sealedIk));
	const rSig = signRecoverFrame(keys.signSecret, 'set_pin', RECOVER_ID, b64e(sealedReq), 1760000000);
	const roster = buildRoster({ userId: U, ts: 1760000000, inboxPub: keys.inboxPub, nodes: [{ id: 'n_1', fp: await vaultFingerprint(nodePub), pub_b64: nodePub }] });
	return {
		inputs: {
			uvk: hex(uvk),
			ik: hex(ik),
			user_id: U,
			item_id: I,
			type: 'login',
			version: 3,
			nonce: hex(nonce),
			passphrase: 'correct horse battery staple',
			salt: hex(salt),
			argon2: { opslimit: 2, memlimit: 67108864 },
			wrap_id: WRAP_ID,
			prf_output: hex(prf),
			cred_id: 'Y3JlZC1pZA',
			recovery_raw: hex(recoveryRaw),
			node_seed: hex(nodeSeed),
			origin_in: 'https://Shop.Example:443/login?x=1',
			roster_ts: 1760000000,
			grant_node_id: 'n_1',
			grant_sealed_ik_hex: hex(sealedIk),
			recover_id: RECOVER_ID,
			recover_ts: 1760000000,
			recover_sealed_request_hex: hex(sealedReq),
			trust_node_id: 'n_1',
			trust_ts: 1760000000,
			item_plaintext: payload
		},
		expected: {
			hkdf_sign_seed: hex(hkdfSign()),
			origin: normOrigin('https://Shop.Example:443/login?x=1'),
			item_payload_blob: b64e(itemBlob),
			wrapped_ik: b64e(wrappedIk),
			passphrase_wrap_key: hex(ppKey),
			passphrase_wrapped_uvk: b64e(ppWrap),
			passkey_wrap_key: hex(pkKey),
			recovery_code: formatRecoveryCode(recoveryRaw),
			recovery_wrap_key: hex(rcKey),
			sign_pub: b64e(keys.signPub),
			inbox_pub: b64e(keys.inboxPub),
			blind_key: hex(keys.blind),
			blind_site_shop_example: blindSite(keys.blind, 'https://shop.example'),
			node_pub: nodePub,
			node_fp: await vaultFingerprint(nodePub),
			roster_canonical: roster,
			roster_sig: signRoster(roster, keys.signSecret),
			grant_message: grantMessage(U, I, 'login', 3, 'n_1', itemBlob, sealedIk),
			grant_sig: b64e(b64d(gSealed).subarray(80)),
			recover_set_pin_message: recoverMessage('set_pin', RECOVER_ID, sealedReq, 1760000000),
			recover_set_pin_sig: rSig.sig,
			trust_message: trustMessage('n_1', await vaultFingerprint(nodePub), 1760000000),
			trust_sig: signTrust(keys.signSecret, 'n_1', await vaultFingerprint(nodePub), 1760000000).sig
		}
	};
}
const hkdfSign = () => hkdf(uvk, 'pv-sign-v1');

describe('test vectors', () => {
	it('match docs/specs/pvault-vectors.json (set VECTORS_WRITE=1 to regenerate)', async () => {
		const v = await compute();
		if (process.env.VECTORS_WRITE || !existsSync(VECTORS)) writeFileSync(VECTORS, JSON.stringify(v, null, 2) + '\n');
		const file = JSON.parse(readFileSync(VECTORS, 'utf8')) as typeof v;
		expect(file.expected).toEqual(v.expected);
		// and every vector opens with the documented inputs
		const s = sodiumNow();
		expect(new TextDecoder().decode(s.unpad(openBlob(ik, b64d(file.expected.item_payload_blob), AAD.item(U, I, 'login', 3)), 256))).toBe(file.inputs.item_plaintext);
		expect(openBlob(uvk, b64d(file.expected.wrapped_ik), AAD.ik(U, I, 'login'))).toEqual(ik);
		expect(verifyRoster(file.expected.roster_canonical, file.expected.roster_sig, file.expected.sign_pub)).toBe(true);
		const sp = b64d(file.expected.sign_pub);
		expect(s.crypto_sign_verify_detached(b64d(file.expected.grant_sig), utf8(file.expected.grant_message), sp)).toBe(true);
		expect(s.crypto_sign_verify_detached(b64d(file.expected.recover_set_pin_sig), utf8(file.expected.recover_set_pin_message), sp)).toBe(true);
		expect(verifyTrust('n_1', file.expected.node_fp, 1760000000, file.expected.trust_sig, file.expected.sign_pub)).toBe(true);
		expect(withVaultFp('curl x | bash -s -- --hub https://h', 'ABCD-EFGH')).toBe('curl x | bash -s -- --hub https://h --vault-fp ABCD-EFGH');
		expect(withVaultFp('cmd --vault-fp X', 'Y')).toBe('cmd --vault-fp X');
		expect(withVaultFp('cmd', '')).toBe('cmd');
		expect(file.expected.recovery_code).toMatch(/^([0-9A-Z]{4}-){7}[0-9A-Z]{4}$/);
	});
});
