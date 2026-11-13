// Device key (PVAULT-CRYPTO 3.4): non-extractable AES-GCM + ECDSA P-256 keys in IndexedDB.
// IndexedDB structured-clones CryptoKeys, so the raw key bytes never exist in JavaScript.
// Entries are keyed per user id: aes:U, ecdsa:U, meta:U, wrapped_uvk:U.
import { b64e, concat, VaultError } from './encoding';
import { deviceUnwrap, deviceWrap } from './crypto';

const DB = 'pv-device';
const STORE = 'keys';

function open(): Promise<IDBDatabase> {
	return new Promise((resolve, reject) => {
		const r = indexedDB.open(DB, 1);
		r.onupgradeneeded = () => {
			if (!r.result.objectStoreNames.contains(STORE)) r.result.createObjectStore(STORE);
		};
		r.onsuccess = () => resolve(r.result);
		r.onerror = () => reject(r.error ?? new Error('IndexedDB unavailable'));
	});
}

async function tx<T>(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest | void): Promise<T | undefined> {
	const db = await open();
	try {
		return await new Promise<T | undefined>((resolve, reject) => {
			const t = db.transaction(STORE, mode);
			const req = fn(t.objectStore(STORE));
			t.oncomplete = () => resolve(req ? (req.result as T) : undefined);
			t.onerror = () => reject(t.error ?? new Error('IndexedDB error'));
			t.onabort = () => reject(t.error ?? new Error('IndexedDB aborted'));
		});
	} finally {
		db.close();
	}
}

const get = <T>(key: string) => tx<T>('readonly', (s) => s.get(key));
const put = (key: string, v: unknown) => tx('readwrite', (s) => s.put(v, key)).then(() => undefined);

export interface DeviceMeta {
	device_id: string;
	user_id: string;
	created_at: number;
}

export async function deviceMeta(userId: string): Promise<DeviceMeta | null> {
	try {
		return (await get<DeviceMeta>(`meta:${userId}`)) ?? null;
	} catch {
		return null;
	}
}

export async function hasDevice(userId: string): Promise<boolean> {
	const m = await deviceMeta(userId);
	if (!m) return false;
	return !!(await get(`aes:${userId}`)) && !!(await get(`ecdsa:${userId}`));
}

/** Create a fresh device identity. Returns what the hub needs (id + SPKI). */
export async function createDevice(userId: string): Promise<{ device_id: string; pub_spki: string; aes: CryptoKey }> {
	const aes = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
	const ecdsa = (await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, false, ['sign', 'verify'])) as CryptoKeyPair;
	const spki = new Uint8Array(await crypto.subtle.exportKey('spki', ecdsa.publicKey));
	if (spki.length !== 91) throw new VaultError('bad_key', 'Unexpected device key format.');
	const { newId } = await import('./encoding');
	const meta: DeviceMeta = { device_id: newId(), user_id: userId, created_at: Math.floor(Date.now() / 1000) };
	await put(`aes:${userId}`, aes);
	await put(`ecdsa:${userId}`, ecdsa);
	await put(`meta:${userId}`, meta);
	return { device_id: meta.device_id, pub_spki: b64e(spki), aes };
}

/** Store UVK wrapped by the device AES key (never the raw UVK). */
export async function saveDeviceWrap(userId: string, uvk: Uint8Array): Promise<void> {
	const meta = await deviceMeta(userId);
	const aes = await get<CryptoKey>(`aes:${userId}`);
	if (!meta || !aes) throw new VaultError('no_device', 'This browser is not registered.');
	await put(`wrapped_uvk:${userId}`, await deviceWrap(aes, userId, meta.device_id, uvk));
}

/** UVK from the local device wrap, or null when this browser is not trusted / has no wrap. */
export async function loadDeviceUvk(userId: string): Promise<Uint8Array | null> {
	try {
		const meta = await deviceMeta(userId);
		const aes = await get<CryptoKey>(`aes:${userId}`);
		const blob = await get<Uint8Array>(`wrapped_uvk:${userId}`);
		if (!meta || !aes || !blob) return null;
		return await deviceUnwrap(aes, userId, meta.device_id, concat(blob));
	} catch {
		return null;
	}
}

/** ECDSA P-256 over the exact bytes: WebCrypto already returns IEEE-P1363 r||s (64 bytes). */
export async function signWithDevice(userId: string, data: Uint8Array): Promise<Uint8Array> {
	const kp = await get<CryptoKeyPair>(`ecdsa:${userId}`);
	if (!kp) throw new VaultError('no_device', 'This browser is not registered.');
	const sig = new Uint8Array(await crypto.subtle.sign({ name: 'ECDSA', hash: 'SHA-256' }, kp.privateKey, data as BufferSource));
	if (sig.length !== 64) throw new VaultError('bad_sig', 'Unexpected signature format.');
	return sig;
}

/** "Forget this device": delete every local key for this user. */
export async function forgetDevice(userId: string): Promise<void> {
	for (const k of ['aes', 'ecdsa', 'meta', 'wrapped_uvk']) {
		try {
			await tx('readwrite', (s) => s.delete(`${k}:${userId}`));
		} catch {
			/* nothing to delete */
		}
	}
}
