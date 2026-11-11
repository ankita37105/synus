// Client-side sealing of secrets. Values are wrapped in a JSON envelope (see
// docs/SYNUS-API.md "Sealed envelope (v1)") and encrypted in the browser with
// libsodium crypto_box_seal to each target node's X25519 public key; only the
// ciphertext is ever sent. Plaintext is never written to any storage.
//
// Sealing is restricted to PINNED nodes: the user confirmed the node's key
// fingerprint out-of-band once, and we refuse to seal if the hub now reports a
// different key (a malicious hub could otherwise swap in its own key).
import type { EnvMeta, ModelMeta, SynusNode } from '$lib/api/types';

type Sodium = typeof import('libsodium-wrappers');
let sodiumPromise: Promise<Sodium> | null = null;

export async function getSodium(): Promise<Sodium> {
	if (!sodiumPromise) {
		sodiumPromise = import('libsodium-wrappers').then(async (m) => {
			const s = (m as unknown as { default?: Sodium }).default ?? (m as unknown as Sodium);
			await s.ready;
			return s;
		});
	}
	return sodiumPromise;
}

function decodeKey(s: Sodium, b64: string): Uint8Array {
	const variants = [
		s.base64_variants.ORIGINAL,
		s.base64_variants.ORIGINAL_NO_PADDING,
		s.base64_variants.URLSAFE,
		s.base64_variants.URLSAFE_NO_PADDING
	];
	for (const v of variants) {
		try {
			const k = s.from_base64(b64.trim(), v);
			if (k.length === s.crypto_box_PUBLICKEYBYTES) return k;
		} catch {
			/* try next */
		}
	}
	throw new Error('This server reported an invalid public key.');
}

// ---------- fingerprints ----------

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
		}
	}
	if (bits > 0) out += B32[(value << (5 - bits)) & 31];
	return out;
}

async function sha256(data: Uint8Array): Promise<Uint8Array> {
	// WebCrypto: the standard libsodium build used here does not ship SHA-256.
	return new Uint8Array(await crypto.subtle.digest('SHA-256', data as BufferSource));
}

/**
 * Fingerprint of a node public key, identical to `synus-link pubkey --fingerprint`:
 * SHA-256 of the raw 32-byte key, first 20 bytes, base32, groups of 4 (space separated).
 * Always computed locally: never trust a fingerprint string supplied by the hub.
 */
export async function pubkeyFingerprint(pubkeyB64: string): Promise<string> {
	const s = await getSodium();
	const raw = decodeKey(s, pubkeyB64);
	const digest = (await sha256(raw)).slice(0, 20);
	return (base32(digest).match(/.{1,4}/g) ?? []).join(' ');
}

/** Normalise a fingerprint for comparison (case, spaces, dashes). */
export function normFingerprint(fp: string): string {
	return fp.replace(/[^A-Za-z0-9]/g, '').toUpperCase();
}

// ---------- pinning ----------

export type Pins = Record<string, string>;
export type PinState = 'none' | 'unverified' | 'pinned' | 'mismatch';

/**
 * - none:       the node has not reported a public key yet
 * - unverified: it has a key the user has never confirmed
 * - pinned:     the reported key equals the confirmed one
 * - mismatch:   the user confirmed a key and the hub now reports another (block + warn)
 */
export function pinState(node: Pick<SynusNode, 'id' | 'pubkey'>, pins: Pins): PinState {
	if (!node.pubkey) return 'none';
	const pinned = pins[node.id];
	if (!pinned) return 'unverified';
	return pinned === node.pubkey ? 'pinned' : 'mismatch';
}

/** Nodes that can currently receive a sealed secret: online AND pinned with a matching key. */
export function sealableNodes(nodes: SynusNode[], pins: Pins): SynusNode[] {
	return nodes.filter((n) => n.status === 'online' && pinState(n, pins) === 'pinned');
}

// ---------- envelope ----------

export interface Envelope {
	v: 1;
	id: string;
	kind: 'model' | 'env';
	/** display name; the node uses the envelope's label, not the frame's */
	label: string;
	provider?: string;
	base_url?: string;
	default_model?: string;
	site_url?: string;
	value: string | { username: string; password: string; extra: string };
	ts: number;
}

const ID_RE = /^[A-Za-z0-9_-]{1,64}$/;
export const isValidSecretId = (id: string) => ID_RE.test(id);

/** 16 random bytes as base64url (22 chars), generated in the browser. */
export function newSecretId(): string {
	const bytes = new Uint8Array(16);
	crypto.getRandomValues(bytes);
	let bin = '';
	for (const b of bytes) bin += String.fromCharCode(b);
	return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export type EnvelopeInput =
	| { id: string; label: string; kind: 'model'; meta: ModelMeta; value: string; ts?: number }
	| {
			id: string;
			label: string;
			kind: 'env';
			meta: EnvMeta;
			value: { username: string; password: string; extra: string };
			ts?: number;
	  };

/** Build the envelope from the user's value plus the metadata the user is looking at. */
export function buildEnvelope(i: EnvelopeInput): Envelope {
	if (!isValidSecretId(i.id)) throw new Error('Invalid secret id.');
	const ts = i.ts ?? Math.floor(Date.now() / 1000);
	if (i.kind === 'model') {
		return {
			v: 1,
			id: i.id,
			kind: 'model',
			label: i.label,
			provider: i.meta.provider,
			...(i.meta.base_url ? { base_url: i.meta.base_url } : {}),
			...(i.meta.default_model ? { default_model: i.meta.default_model } : {}),
			value: i.value,
			ts
		};
	}
	return { v: 1, id: i.id, kind: 'env', label: i.label, site_url: i.meta.site_url, value: i.value, ts };
}

/** Seal `plaintext` once per node (no pin check: use sealEnvelope for real secrets). */
export async function sealForNodes(
	plaintext: string,
	nodes: Pick<SynusNode, 'id' | 'pubkey'>[]
): Promise<Record<string, string>> {
	if (nodes.length === 0) throw new Error('Connect a server first.');
	const s = await getSodium();
	const msg = s.from_string(plaintext);
	const out: Record<string, string> = {};
	try {
		for (const n of nodes) {
			const pk = decodeKey(s, n.pubkey);
			out[n.id] = s.to_base64(s.crypto_box_seal(msg, pk), s.base64_variants.ORIGINAL);
		}
	} finally {
		msg.fill(0);
	}
	return out;
}

/**
 * Seal an envelope for the given nodes. Throws unless EVERY node is pinned and the hub's
 * currently reported key still equals the pinned key. The pinned key is what we encrypt to.
 */
export async function sealEnvelope(
	envelope: Envelope,
	nodes: Pick<SynusNode, 'id' | 'pubkey' | 'name'>[],
	pins: Pins
): Promise<Record<string, string>> {
	if (nodes.length === 0) throw new Error('Connect and verify a server first.');
	for (const n of nodes) {
		const st = pinState(n, pins);
		if (st === 'mismatch')
			throw new Error(`The key for ${n.name ?? 'this server'} changed. Nothing was sent.`);
		if (st !== 'pinned')
			throw new Error(`Verify ${n.name ?? 'this server'} before sending it a secret.`);
	}
	return sealForNodes(
		JSON.stringify(envelope),
		nodes.map((n) => ({ id: n.id, pubkey: pins[n.id] as string }))
	);
}

/** Dev/mock only: a deterministic keypair + opener so the mock node can verify ciphertexts. */
export async function mockNodeKeys(seedText: string) {
	const s = await getSodium();
	const seed = s.crypto_generichash(s.crypto_box_SEEDBYTES, s.from_string(seedText), null);
	const kp = s.crypto_box_seed_keypair(seed);
	return {
		publicKeyB64: s.to_base64(kp.publicKey, s.base64_variants.ORIGINAL),
		open(ctB64: string): string {
			const ct = s.from_base64(ctB64, s.base64_variants.ORIGINAL);
			return s.to_string(s.crypto_box_seal_open(ct, kp.publicKey, kp.privateKey));
		}
	};
}

/** Hex SHA-256 (mock hub stores session tokens hashed). */
export async function sha256Hex(text: string): Promise<string> {
	const s = await getSodium();
	return s.to_hex(await sha256(s.from_string(text)));
}
