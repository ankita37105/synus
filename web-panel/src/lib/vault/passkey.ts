// WebAuthn helpers: registration (with the PRF extension) and PRF evaluation for unlocking.
// PVAULT-CRYPTO 3.2: prf.eval.first = prfSalt (32 random bytes per credential); the browser hashes it itself.
import { b64d, b64e, VaultError } from './encoding';

export const passkeysSupported = () => typeof navigator !== 'undefined' && !!navigator.credentials && typeof PublicKeyCredential !== 'undefined';

// base64url without libsodium (these helpers are also used before the vault module is loaded)
function fromB64u(s: string): Uint8Array {
	const pad = '='.repeat((4 - (s.length % 4)) % 4);
	const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
	return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}
function toB64u(buf: ArrayBuffer | Uint8Array): string {
	const b = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
	let bin = '';
	for (const x of b) bin += String.fromCharCode(x);
	return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

interface CredDescriptorJSON {
	id: string;
	type: 'public-key';
	transports?: AuthenticatorTransport[];
}
interface CreationOptionsJSON {
	challenge: string;
	rp: PublicKeyCredentialRpEntity;
	user: { id: string; name: string; displayName: string };
	pubKeyCredParams: PublicKeyCredentialParameters[];
	excludeCredentials?: CredDescriptorJSON[];
	[k: string]: unknown;
}

function decodeCreation(o: CreationOptionsJSON): PublicKeyCredentialCreationOptions {
	return {
		...(o as object),
		challenge: fromB64u(o.challenge) as BufferSource,
		user: { ...o.user, id: fromB64u(o.user.id) as BufferSource },
		excludeCredentials: (o.excludeCredentials ?? []).map((c) => ({ ...c, id: fromB64u(c.id) as BufferSource }))
	} as PublicKeyCredentialCreationOptions;
}

export interface RegisteredPasskey {
	/** what the hub's register/complete wants */
	credential: unknown;
	prfEnabled: boolean;
	credIdB64: string;
	/** PRF output if the authenticator evaluated it during creation */
	prfFirst: Uint8Array | null;
}

type PrfResults = { enabled?: boolean; results?: { first?: ArrayBuffer } };

/** Create a passkey from the hub's options, asking for PRF evaluation with `prfSalt`. */
export async function registerPasskey(optionsJson: unknown, prfSalt: Uint8Array): Promise<RegisteredPasskey> {
	if (!passkeysSupported()) throw new VaultError('no_webauthn', 'This browser does not support passkeys.');
	const opts = decodeCreation(optionsJson as CreationOptionsJSON);
	const ext = ((opts.extensions ?? {}) as Record<string, unknown>);
	opts.extensions = { ...ext, prf: { eval: { first: prfSalt as BufferSource } } } as AuthenticationExtensionsClientInputs;
	const cred = (await navigator.credentials.create({ publicKey: opts })) as PublicKeyCredential | null;
	if (!cred) throw new VaultError('cancelled', 'Passkey setup was cancelled.');
	const att = cred.response as AuthenticatorAttestationResponse;
	const prf = (cred.getClientExtensionResults() as { prf?: PrfResults }).prf;
	const credIdB64 = toB64u(cred.rawId);
	return {
		credIdB64,
		prfEnabled: !!prf?.enabled || !!prf?.results?.first,
		prfFirst: prf?.results?.first ? new Uint8Array(prf.results.first) : null,
		credential: {
			id: cred.id,
			rawId: credIdB64,
			type: cred.type,
			response: {
				clientDataJSON: toB64u(att.clientDataJSON),
				attestationObject: toB64u(att.attestationObject),
				transports: typeof att.getTransports === 'function' ? att.getTransports() : []
			},
			clientExtensionResults: {}
		}
	};
}

/** Evaluate the PRF for one or more credentials. Returns the credential used and its 32-byte output. */
export async function evalPrf(creds: { credId: string; prfSalt: string }[], opts: { challenge?: Uint8Array } = {}): Promise<{ credId: string; output: Uint8Array }> {
	if (!passkeysSupported()) throw new VaultError('no_webauthn', 'This browser does not support passkeys.');
	const evalByCredential: Record<string, { first: BufferSource }> = {};
	for (const c of creds) evalByCredential[c.credId] = { first: b64d(c.prfSalt) as BufferSource };
	const cred = (await navigator.credentials.get({
		publicKey: {
			challenge: (opts.challenge ?? crypto.getRandomValues(new Uint8Array(32))) as BufferSource,
			allowCredentials: creds.map((c) => ({ type: 'public-key' as const, id: fromB64u(c.credId) as BufferSource })),
			userVerification: 'required',
			extensions: { prf: { evalByCredential } } as AuthenticationExtensionsClientInputs
		}
	})) as PublicKeyCredential | null;
	if (!cred) throw new VaultError('cancelled', 'Passkey was cancelled.');
	const prf = (cred.getClientExtensionResults() as { prf?: PrfResults }).prf;
	const first = prf?.results?.first;
	if (!first) throw new VaultError('no_prf', 'This passkey cannot unlock the vault on this browser.');
	return { credId: toB64u(cred.rawId), output: new Uint8Array(first) };
}

/** Strict mode: assertion over the handshake (challenge = SHA-256(canonical bytes)). */
export async function assertPasskey(request: unknown, challenge: Uint8Array): Promise<unknown> {
	if (!passkeysSupported()) throw new VaultError('no_webauthn', 'This browser does not support passkeys.');
	const r = (request ?? {}) as { allowCredentials?: CredDescriptorJSON[]; rpId?: string; timeout?: number; userVerification?: UserVerificationRequirement };
	const cred = (await navigator.credentials.get({
		publicKey: {
			challenge: challenge as BufferSource,
			...(r.rpId ? { rpId: r.rpId } : {}),
			allowCredentials: (r.allowCredentials ?? []).map((c) => ({ ...c, id: fromB64u(c.id) as BufferSource })),
			userVerification: r.userVerification ?? 'required'
		}
	})) as PublicKeyCredential | null;
	if (!cred) throw new VaultError('cancelled', 'Passkey was cancelled.');
	const a = cred.response as AuthenticatorAssertionResponse;
	return {
		id: cred.id,
		rawId: toB64u(cred.rawId),
		type: cred.type,
		response: {
			clientDataJSON: toB64u(a.clientDataJSON),
			authenticatorData: toB64u(a.authenticatorData),
			signature: toB64u(a.signature),
			userHandle: a.userHandle ? toB64u(a.userHandle) : null
		},
		clientExtensionResults: {}
	};
}

export { b64e };
