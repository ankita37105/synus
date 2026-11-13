// In-memory key ring. UVK and the keys derived from it live ONLY here (never in storage, URL or logs)
// and are zeroed on lock.
import { deriveKeys, VaultError, zero, zeroKeys, type DerivedKeys } from './crypto';

export interface Ring {
	userId: string;
	uvk: Uint8Array;
	keys: DerivedKeys;
}
let ring: Ring | null = null;

export function setRing(userId: string, uvk: Uint8Array): Ring {
	clearRing();
	ring = { userId, uvk, keys: deriveKeys(uvk) };
	return ring;
}
export function hasRing(): boolean {
	return ring !== null;
}
export function getRing(): Ring {
	if (!ring) throw new VaultError('locked', 'The vault is locked.');
	return ring;
}
export function clearRing() {
	if (ring) {
		zero(ring.uvk);
		zeroKeys(ring.keys);
		ring = null;
	}
}
