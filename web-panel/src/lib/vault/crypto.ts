// Private Vault crypto core: implements docs/specs/PVAULT-CRYPTO.md (frozen v1) exactly.
// Everything here is synchronous after `await loadSodium()` except Argon2id.
import { sodiumNow } from './sodium';
import { argon2id, isMobileProfile, type Kdf } from './kdf';
import { b64d, b64e, canonicalJson, concat, crockfordDecode, crockfordEncode, fromUtf8, utf8, VaultError, normOrigin, isId } from './encoding';

export { VaultError };

export const BLOB_VERSION = 0x01;
export const NONCE_BYTES = 24;
export const TAG_BYTES = 16;
export const MIN_BLOB = 1 + NONCE_BYTES + TAG_BYTES;

// ---------- blob (section 1) ----------

export function sealBlob(key: Uint8Array, plaintext: Uint8Array, aad: string, nonce?: Uint8Array): Uint8Array {
	const s = sodiumNow();
	const n = nonce ?? s.randombytes_buf(NONCE_BYTES);
	if (n.length !== NONCE_BYTES) throw new VaultError('bad_nonce', 'nonce must be 24 bytes');
	const ct = s.crypto_aead_xchacha20poly1305_ietf_encrypt(plaintext, utf8(aad), null, n, key);
	return concat(Uint8Array.of(BLOB_VERSION), n, ct);
}

export function openBlob(key: Uint8Array, blob: Uint8Array, aad: string): Uint8Array {
	const s = sodiumNow();
	if (blob.length < MIN_BLOB) throw new VaultError('bad_blob', 'Encrypted data is too short.');
	if (blob[0] !== BLOB_VERSION) throw new VaultError('update_required', 'This data needs a newer version of Synus.');
	try {
		return s.crypto_aead_xchacha20poly1305_ietf_decrypt(null, blob.subarray(1 + NONCE_BYTES), utf8(aad), blob.subarray(1, 1 + NONCE_BYTES), key);
	} catch {
		throw new VaultError('decrypt_failed', 'Could not decrypt (wrong key or data was tampered with).');
	}
}

export const sealB64 = (key: Uint8Array, pt: Uint8Array, aad: string) => b64e(sealBlob(key, pt, aad));
export const openB64 = (key: Uint8Array, text: string, aad: string) => openBlob(key, b64d(text), aad);

/** AAD strings (section 1 table). */
export const AAD = {
	item: (u: string, i: string, t: string, n: number) => `pv1|item|${u}|${i}|${t}|${n}`,
	ik: (u: string, i: string, t: string) => `pv1|ik|${u}|${i}|${t}`,
	uvk: (u: string, kind: string, wrapId: string) => `pv1|uvk|${u}|${kind}|${wrapId}`,
	dev: (u: string, deviceId: string) => `pv1|dev|${u}|${deviceId}`,
	node: (u: string, i: string, n: number) => `pv1|node|${u}|${i}|${n}`
};

// ---------- HKDF-SHA256, empty salt, L=32 (section 0) ----------

function hmac(key: Uint8Array, msg: Uint8Array): Uint8Array {
	return sodiumNow().crypto_auth_hmacsha256(msg, key);
}

export function hkdf(ikm: Uint8Array, info: string): Uint8Array {
	const prk = hmac(new Uint8Array(32), ikm); // salt = HashLen zero bytes
	return hmac(prk, concat(utf8(info), Uint8Array.of(1)));
}

// ---------- key hierarchy (section 2) ----------

export interface DerivedKeys {
	signPub: Uint8Array;
	signSecret: Uint8Array;
	inboxPub: Uint8Array;
	inboxSecret: Uint8Array;
	blind: Uint8Array;
}

export function newUvk(): Uint8Array {
	return sodiumNow().randombytes_buf(32);
}

export function deriveKeys(uvk: Uint8Array): DerivedKeys {
	const s = sodiumNow();
	const sign = s.crypto_sign_seed_keypair(hkdf(uvk, 'pv-sign-v1'));
	const inbox = s.crypto_box_seed_keypair(hkdf(uvk, 'pv-inbox-v1'));
	return {
		signPub: sign.publicKey,
		signSecret: sign.privateKey,
		inboxPub: inbox.publicKey,
		inboxSecret: inbox.privateKey,
		blind: hkdf(uvk, 'pv-blind-v1')
	};
}

export function zero(...bufs: (Uint8Array | null | undefined)[]) {
	const s = sodiumNow();
	for (const b of bufs) if (b) s.memzero(b);
}
export function zeroKeys(k: DerivedKeys | null) {
	if (k) zero(k.signSecret, k.inboxSecret, k.blind);
}

/** blind_site = B64(HMAC-SHA256(BK, normOrigin)) */
export function blindSite(bk: Uint8Array, origin: string): string {
	return b64e(hmac(bk, utf8(normOrigin(origin))));
}

/**
 * Public origin hash the hub and servers use for saved-session health and per-site settings:
 * base64url(SHA-256("pv1|site|" + normOrigin)). Unlike blindSite() it needs no key.
 */
export function originHash(origin: string): string {
	return b64e(sodiumNow().crypto_hash_sha256(utf8(`pv1|site|${normOrigin(origin)}`)));
}

// ---------- wraps (section 3) ----------

export interface Keywrap {
	id: string;
	kind: 'passphrase' | 'passkey' | 'recovery' | 'node';
	label?: string;
	params: Record<string, unknown>;
	wrapped_uvk: string;
	created_at?: number;
}
export type NewKeywrap = Pick<Keywrap, 'id' | 'kind' | 'params' | 'wrapped_uvk'> & { label?: string };

export const ARGON = {
	desktop: { memlimit: 268435456, opslimit: 3 },
	mobile: { memlimit: 67108864, opslimit: 3 },
	floor: { memlimit: 67108864, opslimit: 2 }
} as const;

export interface PassphraseParams {
	alg: 'argon2id13';
	opslimit: number;
	memlimit: number;
	salt: string;
}

export const WEAK_PARAMS_MESSAGE = 'Vault parameters are too weak. Contact support.';
export const MIN_PASSPHRASE = 12;

/** Enforced on create AND on every unwrap of a record loaded from the hub. */
export function checkPassphraseParams(p: unknown): PassphraseParams {
	const o = p as Partial<PassphraseParams> | null;
	const weak = () => new VaultError('weak_params', WEAK_PARAMS_MESSAGE);
	if (!o || typeof o !== 'object') throw weak();
	if (o.alg !== 'argon2id13') throw weak();
	if (!Number.isInteger(o.opslimit) || (o.opslimit as number) < ARGON.floor.opslimit) throw weak();
	if (!Number.isInteger(o.memlimit) || (o.memlimit as number) < ARGON.floor.memlimit) throw weak();
	let salt: Uint8Array;
	try {
		salt = b64d(String(o.salt));
	} catch {
		throw weak();
	}
	if (salt.length !== 16) throw weak();
	return o as PassphraseParams;
}

export const normPassphrase = (p: string) => p.normalize('NFKC');

export async function passphraseWrapKey(passphrase: string, params: PassphraseParams, kdf: Kdf = argon2id): Promise<Uint8Array> {
	const p = checkPassphraseParams(params);
	return kdf(utf8(normPassphrase(passphrase)), b64d(p.salt), p.opslimit, p.memlimit);
}

export function newPassphraseParams(mobile = isMobileProfile()): PassphraseParams {
	const prof = mobile ? ARGON.mobile : ARGON.desktop;
	return { alg: 'argon2id13', opslimit: prof.opslimit, memlimit: prof.memlimit, salt: b64e(sodiumNow().randombytes_buf(16)) };
}

function wrapWith(userId: string, kind: Keywrap['kind'], id: string, wrapKey: Uint8Array, uvk: Uint8Array): string {
	return sealB64(wrapKey, uvk, AAD.uvk(userId, kind, id));
}
function unwrapWith(userId: string, w: Pick<Keywrap, 'kind' | 'id' | 'wrapped_uvk'>, wrapKey: Uint8Array): Uint8Array {
	const uvk = openB64(wrapKey, w.wrapped_uvk, AAD.uvk(userId, w.kind, w.id));
	if (uvk.length !== 32) throw new VaultError('bad_blob', 'Unexpected key length.');
	return uvk;
}

export async function createPassphraseWrap(
	userId: string,
	uvk: Uint8Array,
	passphrase: string,
	opts: { id?: string; params?: PassphraseParams; kdf?: Kdf } = {}
): Promise<NewKeywrap> {
	if ([...normPassphrase(passphrase)].length < MIN_PASSPHRASE)
		throw new VaultError('weak_passphrase', `Use at least ${MIN_PASSPHRASE} characters.`);
	const id = opts.id ?? b64e(sodiumNow().randombytes_buf(16));
	const params = opts.params ?? newPassphraseParams();
	const key = await passphraseWrapKey(passphrase, params, opts.kdf);
	try {
		return { id, kind: 'passphrase', params: { ...params }, wrapped_uvk: wrapWith(userId, 'passphrase', id, key, uvk) };
	} finally {
		zero(key);
	}
}

export async function unwrapPassphrase(userId: string, w: Keywrap, passphrase: string, kdf?: Kdf): Promise<Uint8Array> {
	const params = checkPassphraseParams(w.params);
	const key = await passphraseWrapKey(passphrase, params, kdf);
	try {
		return unwrapWith(userId, w, key);
	} catch (e) {
		if (e instanceof VaultError && e.code === 'decrypt_failed') throw new VaultError('wrong_secret', 'That passphrase is not right.');
		throw e;
	} finally {
		zero(key);
	}
}

// passkey (3.2)
export interface PasskeyParams {
	cred_id: string;
	prf_salt: string;
}
export function passkeyWrapKey(prfOutput: Uint8Array, credIdB64: string): Uint8Array {
	return hkdf(prfOutput, `pv-passkey-v1|${credIdB64}`);
}
export function createPasskeyWrap(
	userId: string,
	uvk: Uint8Array,
	prfOutput: Uint8Array,
	credIdB64: string,
	prfSalt: Uint8Array,
	id = b64e(sodiumNow().randombytes_buf(16))
): NewKeywrap {
	if (prfSalt.length !== 32) throw new VaultError('bad_params', 'prf salt must be 32 bytes');
	const key = passkeyWrapKey(prfOutput, credIdB64);
	try {
		return { id, kind: 'passkey', params: { cred_id: credIdB64, prf_salt: b64e(prfSalt) }, wrapped_uvk: wrapWith(userId, 'passkey', id, key, uvk) };
	} finally {
		zero(key);
	}
}
export function unwrapPasskey(userId: string, w: Keywrap, prfOutput: Uint8Array): Uint8Array {
	const credId = String((w.params as Partial<PasskeyParams>).cred_id ?? '');
	const key = passkeyWrapKey(prfOutput, credId);
	try {
		return unwrapWith(userId, w, key);
	} finally {
		zero(key);
	}
}

// recovery (3.3)
export function newRecoveryRaw(): Uint8Array {
	return sodiumNow().randombytes_buf(20);
}
/** 32 Crockford chars in 8 groups of 4. */
export function formatRecoveryCode(raw: Uint8Array): string {
	if (raw.length !== 20) throw new VaultError('bad_code', 'recovery code must be 20 bytes');
	return (crockfordEncode(raw).match(/.{4}/g) ?? []).join('-');
}
export function parseRecoveryCode(input: string): Uint8Array {
	const t = input.replace(/[\s-]/g, '').toUpperCase().replace(/[IL]/g, '1').replace(/O/g, '0');
	if (t.length !== 32) throw new VaultError('bad_code', 'A recovery code has 32 letters and numbers.');
	const raw = crockfordDecode(t);
	if (raw.length !== 20) throw new VaultError('bad_code', 'That recovery code is not valid.');
	return raw;
}
export const recoveryWrapKey = (raw: Uint8Array) => hkdf(raw, 'pv-recovery-v1');
export function createRecoveryWrap(userId: string, uvk: Uint8Array, raw: Uint8Array, id = b64e(sodiumNow().randombytes_buf(16))): NewKeywrap {
	const key = recoveryWrapKey(raw);
	try {
		return { id, kind: 'recovery', params: {}, wrapped_uvk: wrapWith(userId, 'recovery', id, key, uvk) };
	} finally {
		zero(key);
	}
}
export function unwrapRecovery(userId: string, w: Keywrap, raw: Uint8Array): Uint8Array {
	const key = recoveryWrapKey(raw);
	try {
		return unwrapWith(userId, w, key);
	} catch (e) {
		if (e instanceof VaultError && e.code === 'decrypt_failed') throw new VaultError('wrong_secret', 'That recovery code is not right.');
		throw e;
	} finally {
		zero(key);
	}
}

// node seal (3.5): sealed box, no AAD
export function sealUvkToNode(uvk: Uint8Array, nodeVaultPubB64: string): string {
	const pub = b64d(nodeVaultPubB64);
	if (pub.length !== 32) throw new VaultError('bad_key', 'Invalid server vault key.');
	return b64e(sodiumNow().crypto_box_seal(uvk, pub));
}

// ---------- device wrap (3.4): WebCrypto AES-GCM ----------

export async function deviceWrap(aes: CryptoKey, userId: string, deviceId: string, uvk: Uint8Array, iv?: Uint8Array): Promise<Uint8Array> {
	const ivb = iv ?? crypto.getRandomValues(new Uint8Array(12));
	const ct = new Uint8Array(
		await crypto.subtle.encrypt({ name: 'AES-GCM', iv: ivb as BufferSource, additionalData: utf8(AAD.dev(userId, deviceId)) as BufferSource }, aes, uvk as BufferSource)
	);
	return concat(ivb, ct);
}
export async function deviceUnwrap(aes: CryptoKey, userId: string, deviceId: string, blob: Uint8Array): Promise<Uint8Array> {
	if (blob.length < 12 + 16 + 32) throw new VaultError('bad_blob', 'Device key data is too short.');
	try {
		return new Uint8Array(
			await crypto.subtle.decrypt(
				{ name: 'AES-GCM', iv: blob.slice(0, 12) as BufferSource, additionalData: utf8(AAD.dev(userId, deviceId)) as BufferSource },
				aes,
				blob.slice(12) as BufferSource
			)
		);
	} catch {
		throw new VaultError('decrypt_failed', 'Could not open the device key.');
	}
}

// ---------- items (section 4) ----------

export type ItemType = 'env' | 'login' | 'note' | 'session' | 'connector_dek';
export const ITEM_TYPES: ItemType[] = ['env', 'login', 'note', 'session', 'connector_dek'];

export interface BasePayload {
	v: 1;
	/** Synus extra (ignored by nodes): which servers may use this item. "all" or node ids. */
	scope?: 'all' | string[];
	[extra: string]: unknown;
}
export interface EnvPayload extends BasePayload {
	label: string;
	name: string;
	value: string;
	allowed_hosts: string[];
	notes: string;
	/** The website this key belongs to (a host name), so bots know which key to use where. */
	site?: string;
}
export interface LoginPayload extends BasePayload {
	label: string;
	url: string;
	origins: string[];
	username: string;
	password: string;
	totp_secret?: string;
	allowed_hosts: string[];
	notes: string;
	/** Let Synus refresh the saved session in the background. Absent means true. */
	keep_alive?: boolean;
	/** The site logs out other devices when one signs in. */
	single_session?: boolean;
	/** The server that should hold the only session when single_session is set. */
	owner_node?: string;
	/** Set on agent-created accounts: 'agent', with the server in source_node. */
	source?: string;
	source_node?: string;
	/** Id of the agent signup that created this login; lets a later save from the same signup update it without review. */
	signup_id?: string;
	/** Revision of an agent signup (bumped by each replace); an older message never overwrites a newer one. */
	signup_rev?: number;
	/** Unix seconds when the login was first saved. */
	created_at?: number;
	previous_passwords?: { password: string; replaced_at: number }[];
}
export interface NotePayload extends BasePayload {
	title: string;
	body: string;
}
export interface SessionPayload extends BasePayload {
	label: string;
	origin: string;
	storage_state: { cookies: unknown[]; origins: unknown[] };
	captured_at: number;
	node_id?: string;
	single_session?: boolean;
	owner_node?: string;
}
export interface ConnectorDekPayload extends BasePayload {
	label: string;
	connector_id: string;
	dek: string;
}
export type Payload = EnvPayload | LoginPayload | NotePayload | SessionPayload | ConnectorDekPayload;

export const LABEL_RE = /^[A-Za-z0-9._ -]{1,64}$/;
export const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;
const HOST_RE = /^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$/;

/** Hostnames only: lowercase, optional `*.` prefix, no port, no path. IPs only when exact. */
export function normHost(input: string): string {
	let t = input.trim().toLowerCase();
	if (!t) throw new VaultError('bad_host', 'Enter a host name.');
	if (/^[a-z]+:\/\//.test(t)) {
		try {
			t = new URL(t).hostname;
		} catch {
			throw new VaultError('bad_host', `“${input}” is not a valid host.`);
		}
	}
	if (t.includes('/') || t.includes(':') || t.includes(' ') || !HOST_RE.test(t)) throw new VaultError('bad_host', `“${input}” is not a valid host name.`);
	if (/^\*\.\d+(\.\d+)*$/.test(t)) throw new VaultError('bad_host', 'Wildcards cannot be used with IP addresses.');
	return t;
}

/** The host of a website the user typed ("higgsfield.ai", "https://www.higgsfield.ai/docs"); '' when empty. */
export function siteHost(input: string): string {
	let t = input.trim();
	if (!t) return '';
	if (!/^[a-z]+:\/\//i.test(t)) t = `https://${t}`;
	let host: string;
	try {
		host = new URL(t).hostname;
	} catch {
		throw new VaultError('bad_host', `“${input.trim()}” is not a website address.`);
	}
	host = normHost(host.replace(/^www\./, ''));
	if (!host.includes('.') || host.startsWith('*.')) throw new VaultError('bad_host', `“${input.trim()}” is not a website address.`);
	return host;
}

export function parseHosts(text: string): string[] {
	const out = new Set<string>();
	for (const part of text.split(/[\s,]+/)) if (part.trim()) out.add(normHost(part));
	return [...out];
}

export function itemLabel(type: ItemType, p: Payload | Record<string, unknown>): string {
	const o = p as Record<string, unknown>;
	return String((type === 'note' ? o.title : o.label) ?? '');
}

/** Throws VaultError(code, message) when a payload is malformed. Extra fields are preserved. */
export function validatePayload(type: ItemType, p: Record<string, unknown>): void {
	if (p.v !== 1) throw new VaultError('update_required', 'This item needs a newer version of Synus.');
	const label = itemLabel(type, p);
	if (type !== 'note' && !LABEL_RE.test(label)) throw new VaultError('bad_label', 'Names use 1 to 64 letters, numbers, spaces, dots, dashes or underscores.');
	if (type === 'note' && !/^.{1,64}$/s.test(label)) throw new VaultError('bad_label', 'Give the note a title (up to 64 characters).');
	if (type === 'env') {
		if (!ENV_NAME_RE.test(String(p.name ?? ''))) throw new VaultError('bad_name', 'The variable name may use letters, numbers and underscores and cannot start with a number.');
		if (typeof p.value !== 'string' || !p.value) throw new VaultError('bad_value', 'Enter the value.');
	}
	if (type === 'login') {
		if (!Array.isArray(p.origins) || p.origins.length === 0) throw new VaultError('bad_url', 'Enter the website address.');
		for (const o of p.origins as string[]) if (normOrigin(o) !== o) throw new VaultError('bad_url', 'The website address is not normalised.');
	}
	if (type === 'session') {
		const o = String(p.origin ?? '');
		if (normOrigin(o) !== o) throw new VaultError('bad_url', 'The website address is not normalised.');
	}
	if (type === 'connector_dek') {
		if (typeof p.connector_id !== 'string' || !p.connector_id) throw new VaultError('bad_connector', 'The connector key needs a connector id.');
		if (!isConnectorDek(p.dek)) throw new VaultError('bad_dek', 'The connector key must be base64 of 32 bytes.');
	}
	if (type === 'env' || type === 'login')
		for (const h of (p.allowed_hosts as string[] | undefined) ?? []) if (normHost(h) !== h) throw new VaultError('bad_host', `“${h}” is not a valid host.`);
}

/** A connector DEK in a vault item is URL-safe unpadded base64 (PVAULT-CRYPTO 0) of exactly 32 bytes; nodes reject anything else. */
export function isConnectorDek(v: unknown): v is string {
	return typeof v === 'string' && /^[A-Za-z0-9_-]{43}$/.test(v);
}

export function sealPayload(ik: Uint8Array, userId: string, itemId: string, type: ItemType, version: number, payload: Record<string, unknown>): string {
	const s = sodiumNow();
	validatePayload(type, payload);
	const padded = s.pad(utf8(JSON.stringify(payload)), 256);
	return sealB64(ik, padded, AAD.item(userId, itemId, type, version));
}
export function openPayload(ik: Uint8Array, userId: string, itemId: string, type: ItemType, version: number, ct: string): Record<string, unknown> {
	const s = sodiumNow();
	const padded = openB64(ik, ct, AAD.item(userId, itemId, type, version));
	const obj = JSON.parse(fromUtf8(s.unpad(padded, 256))) as Record<string, unknown>;
	if (typeof obj.v === 'number' && obj.v > 1) throw new VaultError('update_required', 'This item needs a newer version of Synus.');
	return obj;
}
export function wrapIk(uvk: Uint8Array, userId: string, itemId: string, type: ItemType, ik: Uint8Array): string {
	return sealB64(uvk, ik, AAD.ik(userId, itemId, type));
}
export function unwrapIk(uvk: Uint8Array, userId: string, itemId: string, type: ItemType, wrapped: string): Uint8Array {
	const ik = openB64(uvk, wrapped, AAD.ik(userId, itemId, type));
	if (ik.length !== 32) throw new VaultError('bad_blob', 'Unexpected item key length.');
	return ik;
}
export const newIk = () => sodiumNow().randombytes_buf(32);

/** sealed_ik for one node (section 5). `nodePub` must come from the verified roster / user pin. */
export function sealIkForNode(ik: Uint8Array, nodeVaultPubB64: string): string {
	const pub = b64d(nodeVaultPubB64);
	if (pub.length !== 32) throw new VaultError('bad_key', 'Invalid server vault key.');
	return b64e(sodiumNow().crypto_box_seal(ik, pub));
}

// ---------- roster (section 6) ----------

export interface RosterNode {
	id: string;
	fp: string;
	pub_b64: string;
}
export interface Roster {
	v: 1;
	user_id: string;
	ts: number;
	inbox_pub: string;
	nodes: RosterNode[];
}

export function buildRoster(r: { userId: string; ts: number; inboxPub: Uint8Array; nodes: RosterNode[] }): string {
	const nodes = [...r.nodes].sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
	return canonicalJson({ inbox_pub: b64e(r.inboxPub), nodes, ts: r.ts, user_id: r.userId, v: 1 });
}
export function signRoster(canonical: string, signSecret: Uint8Array): string {
	return b64e(sodiumNow().crypto_sign_detached(concat(utf8('pv1|roster|'), utf8(canonical)), signSecret));
}
export function verifyRoster(canonical: string, sigB64: string, signPubB64: string): boolean {
	try {
		return sodiumNow().crypto_sign_verify_detached(b64d(sigB64), concat(utf8('pv1|roster|'), utf8(canonical)), b64d(signPubB64));
	} catch {
		return false;
	}
}
/** Parse a roster string and insist it is in canonical form (sorted keys, no whitespace). */
export function parseRoster(canonical: string): Roster {
	const o = JSON.parse(canonical) as Roster;
	if (canonicalJson(o) !== canonical) throw new VaultError('bad_roster', 'Server list is not in canonical form.');
	if (o.v !== 1) throw new VaultError('update_required', 'This server list needs a newer version of Synus.');
	return o;
}

// ---------- inbox (section 7) ----------

export interface InboxMessage {
	type: 'save_login' | 'session' | 'env' | string;
	payload: Record<string, unknown>;
	node_id: string;
	ts: number;
}
export function openInbox(inboxPub: Uint8Array, inboxSecret: Uint8Array, sealedB64: string): InboxMessage {
	const s = sodiumNow();
	let plain: Uint8Array;
	try {
		plain = s.crypto_box_seal_open(b64d(sealedB64), inboxPub, inboxSecret);
	} catch {
		throw new VaultError('decrypt_failed', 'Could not open an inbox message.');
	}
	const m = JSON.parse(fromUtf8(plain)) as InboxMessage;
	if (!m || typeof m.type !== 'string' || typeof m.payload !== 'object' || m.payload === null) throw new VaultError('bad_blob', 'Malformed inbox message.');
	return m;
}
/** What a node does (used by tests): seal a message to the inbox key. */
export function sealInboxMessage(inboxPub: Uint8Array, msg: InboxMessage): string {
	return b64e(sodiumNow().crypto_box_seal(utf8(JSON.stringify(msg)), inboxPub));
}

// ---------- step-up (section 8) ----------

export function stepupSig(nonceB64: string, signSecret: Uint8Array): string {
	return b64e(sodiumNow().crypto_sign_detached(concat(utf8('pv1|stepup|'), b64d(nonceB64)), signSecret));
}

// ---------- fingerprints (vault public keys) ----------

const B32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
function base32(bytes: Uint8Array): string {
	let bits = 0;
	let value = 0;
	let out = '';
	for (const b of bytes) {
		value = (value << 8) | b;
		bits += 8;
		while (bits >= 5) {
			out += B32[(value >>> (bits - 5)) & 31];
			bits -= 5;
			value &= (1 << bits) - 1;
		}
	}
	if (bits > 0) out += B32[(value << (5 - bits)) & 31];
	return out;
}
/** SHA-256 of the raw 32-byte key, first 20 bytes, base32, groups of 4 joined by `-`. */
export async function vaultFingerprint(pubB64: string): Promise<string> {
	const raw = b64d(pubB64);
	if (raw.length !== 32) throw new VaultError('bad_key', 'Invalid server vault key.');
	const d = new Uint8Array(await crypto.subtle.digest('SHA-256', raw as BufferSource)).slice(0, 20);
	return (base32(d).match(/.{1,4}/g) ?? []).join('-');
}
export const normFp = (fp: string) => fp.replace(/[^A-Za-z0-9]/g, '').toUpperCase();

export { isId };

// ---------- signed hub-relayed frames (PVAULT-CRYPTO 6.2 / PVAULT-NODE 2.1, 6) ----------
// The hub can seal anything to a node's public key, so grants and recovery frames carry an Ed25519
// signature by the vault signing key (the key pinned in the roster).

const sha256hex = (b: Uint8Array) => {
	const d = sodiumNow().crypto_hash_sha256(b);
	let o = '';
	for (const x of d) o += x.toString(16).padStart(2, '0');
	return o;
};

/** "pv1|grant|"+user+"|"+item_id+"|"+type+"|"+version+"|"+node_id+"|"+hex(sha256(ct))+"|"+hex(sha256(sealed_ik)). ct and sealed_ik are the raw bytes. */
export function grantMessage(userId: string, itemId: string, type: string, version: number, nodeId: string, ct: Uint8Array, sealedIk: Uint8Array): string {
	return `pv1|grant|${userId}|${itemId}|${type}|${version}|${nodeId}|${sha256hex(ct)}|${sha256hex(sealedIk)}`;
}

/** sealed_ik as sent to the hub for a signed grant: sealed box (80 bytes) followed by the 64-byte signature. */
export function signGrantSealedIk(signSecret: Uint8Array, userId: string, itemId: string, type: string, version: number, nodeId: string, ctB64: string, sealedIkB64: string): string {
	const sealed = b64d(sealedIkB64);
	const sig = sodiumNow().crypto_sign_detached(utf8(grantMessage(userId, itemId, type, version, nodeId, b64d(ctB64), sealed)), signSecret);
	return b64e(concat(sealed, sig));
}

/** "pv1|recover|"+action+"|"+recovery_id+"|"+hex(sha256(sealed_request))+"|"+ts */
export function recoverMessage(action: 'set_pin' | 'start', recoveryId: string, sealedRequest: Uint8Array, ts: number): string {
	return `pv1|recover|${action}|${recoveryId}|${sha256hex(sealedRequest)}|${ts}`;
}

/** Signature for a recovery set_pin / start frame. The node refuses unsigned, stale (>10 min) or replayed frames. */
export function signRecoverFrame(signSecret: Uint8Array, action: 'set_pin' | 'start', recoveryId: string, sealedRequestB64: string, ts = Math.floor(Date.now() / 1000)): { ts: number; sig: string } {
	return { ts, sig: b64e(sodiumNow().crypto_sign_detached(utf8(recoverMessage(action, recoveryId, b64d(sealedRequestB64), ts)), signSecret)) };
}

/** Seal a recovery request to the node vault key and sign it (set_pin: {pin}; start: {pin,eph_pub,device_spki,recovery_id}). */
export function buildRecoveryFrame(signSecret: Uint8Array, action: 'set_pin' | 'start', recoveryId: string, request: Record<string, unknown>, nodeVaultPubB64: string, ts?: number): { recovery_id: string; sealed_request: string; ts: number; sig: string } {
	const pub = b64d(nodeVaultPubB64);
	if (pub.length !== 32) throw new VaultError('bad_key', 'Invalid server vault key.');
	const sealed = b64e(sodiumNow().crypto_box_seal(utf8(JSON.stringify(request)), pub));
	return { recovery_id: recoveryId, sealed_request: sealed, ...signRecoverFrame(signSecret, action, recoveryId, sealed, ts) };
}
