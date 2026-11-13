// Open-vault handshake client (PVAULT-API 4.2). Pure logic: the caller injects the API calls
// and the device signer so the exact bytes that are signed can be tested.
import { b64e, utf8, VaultError } from './encoding';

export interface HandshakeBegin {
	handshake_id: string;
	challenge: string;
	expires_at: number;
	strict: boolean;
	passkey_request: unknown | null;
}
export interface HandshakeResult {
	open_until: number;
	lock_state: string;
	device_id: string;
}

export interface ChallengeFields {
	device_id: string;
	exp: number;
	hid: string;
	iat: number;
	nonce: string;
	origin: string;
	sid: string;
	user_id: string;
	v: number;
}

/** Everything the client MUST check before signing a challenge. */
export function checkChallenge(challenge: string, expect: { deviceId: string; origin: string; handshakeId?: string; userId?: string }): ChallengeFields {
	let c: ChallengeFields;
	try {
		c = JSON.parse(challenge) as ChallengeFields;
	} catch {
		throw new VaultError('bad_challenge', 'The server sent an invalid challenge.');
	}
	if (!c || typeof c !== 'object') throw new VaultError('bad_challenge', 'The server sent an invalid challenge.');
	if (c.v !== 1) throw new VaultError('update_required', 'Update required.');
	if (c.device_id !== expect.deviceId) throw new VaultError('bad_challenge', 'The challenge is for a different device.');
	if (c.origin !== expect.origin) throw new VaultError('bad_challenge', 'The challenge is for a different site.');
	if (!Number.isInteger(c.exp) || !Number.isInteger(c.iat) || c.exp - c.iat > 30 || c.exp <= c.iat) throw new VaultError('bad_challenge', 'The challenge lifetime is not valid.');
	if (expect.handshakeId && c.hid !== expect.handshakeId) throw new VaultError('bad_challenge', 'The challenge belongs to a different handshake.');
	if (expect.userId && c.user_id !== expect.userId) throw new VaultError('bad_challenge', 'The challenge is for a different account.');
	return c;
}

export interface HandshakeDeps {
	begin: (deviceId: string) => Promise<HandshakeBegin>;
	complete: (body: { handshake_id: string; device_id: string; sig: string; passkey_assertion?: unknown }) => Promise<HandshakeResult>;
	/** ECDSA P-256 / SHA-256, raw r||s (64 bytes) over exactly these bytes */
	sign: (data: Uint8Array) => Promise<Uint8Array>;
	/** strict mode: produce a WebAuthn assertion for the request */
	passkey?: (request: unknown, challengeBytes: Uint8Array) => Promise<unknown>;
	origin: string;
	userId: string;
}

export async function runHandshake(deviceId: string, d: HandshakeDeps): Promise<HandshakeResult> {
	const b = await d.begin(deviceId);
	checkChallenge(b.challenge, { deviceId, origin: d.origin, handshakeId: b.handshake_id, userId: d.userId });
	const bytes = utf8(b.challenge); // sign the EXACT bytes of the string
	const sig = await d.sign(bytes);
	if (sig.length !== 64) throw new VaultError('bad_sig', 'Unexpected signature format.');
	let assertion: unknown;
	if (b.strict) {
		if (!d.passkey) throw new VaultError('passkey_required', 'This vault requires your passkey to open.');
		const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes as BufferSource)); // WebAuthn challenge = SHA-256(canonical bytes)
		assertion = await d.passkey(b.passkey_request, hash);
	}
	return d.complete({ handshake_id: b.handshake_id, device_id: deviceId, sig: b64e(sig), ...(assertion ? { passkey_assertion: assertion } : {}) });
}
