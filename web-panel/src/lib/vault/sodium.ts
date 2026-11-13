// Lazy loader for the libsodium SUMO build. Argon2id (crypto_pwhash), HMAC-SHA256 and
// friends only exist in the sumo build; it is only ever imported from the vault module so
// the main bundle (and the sealing code in lib/crypto/seal.ts, which keeps the standard
// build) is unaffected.
export type Sodium = typeof import('libsodium-wrappers-sumo');

let promise: Promise<Sodium> | null = null;
let ready: Sodium | null = null;

export function loadSodium(): Promise<Sodium> {
	if (!promise) {
		promise = import('libsodium-wrappers-sumo').then(async (m) => {
			const s = (m as unknown as { default?: Sodium }).default ?? (m as unknown as Sodium);
			await s.ready;
			ready = s;
			return s;
		});
	}
	return promise;
}

/** Sodium after `await loadSodium()` (throws if used before). */
export function sodiumNow(): Sodium {
	if (!ready) throw new Error('vault crypto is not initialised');
	return ready;
}
