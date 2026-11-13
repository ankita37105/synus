// Argon2id runs in a Web Worker so the UI never freezes (256 MiB / 3 passes takes seconds).
// Where Workers do not exist (unit tests, very old browsers) it runs on the calling thread.
import { loadSodium } from './sodium';

export type Kdf = (pass: Uint8Array, salt: Uint8Array, ops: number, mem: number) => Promise<Uint8Array>;

export async function argon2idDirect(pass: Uint8Array, salt: Uint8Array, ops: number, mem: number): Promise<Uint8Array> {
	const s = await loadSodium();
	return s.crypto_pwhash(32, pass, salt, ops, mem, s.crypto_pwhash_ALG_ARGON2ID13);
}

function runInWorker(pass: Uint8Array, salt: Uint8Array, ops: number, mem: number): Promise<Uint8Array> {
	return new Promise((resolve, reject) => {
		let w: Worker;
		try {
			w = new Worker(new URL('./kdf.worker.ts', import.meta.url), { type: 'module' });
		} catch (e) {
			reject(e);
			return;
		}
		w.onmessage = (ev: MessageEvent<{ key?: Uint8Array; error?: string }>) => {
			w.terminate();
			if (ev.data.key) resolve(ev.data.key);
			else reject(new Error(ev.data.error || 'key derivation failed'));
		};
		w.onerror = (ev) => {
			w.terminate();
			reject(new Error(ev.message || 'key derivation worker failed'));
		};
		w.postMessage({ pass, salt, ops, mem });
	});
}

export const argon2id: Kdf = async (pass, salt, ops, mem) => {
	if (typeof Worker !== 'undefined') {
		try {
			return await runInWorker(pass, salt, ops, mem);
		} catch {
			/* fall through to the main thread */
		}
	}
	return argon2idDirect(pass, salt, ops, mem);
};

/** Coarse pointer or <= 4 GB of device memory: use the 64 MiB mobile profile. */
export function isMobileProfile(): boolean {
	try {
		const nav = navigator as Navigator & { deviceMemory?: number };
		if (typeof nav.deviceMemory === 'number' && nav.deviceMemory <= 4) return true;
		if (typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches) return true;
		return /Android|iPhone|iPad|iPod|Mobile/i.test(nav.userAgent || '');
	} catch {
		return false;
	}
}
