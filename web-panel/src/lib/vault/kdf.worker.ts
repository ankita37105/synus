/// <reference lib="webworker" />
import { argon2idDirect } from './kdf';

self.onmessage = async (ev: MessageEvent<{ pass: Uint8Array; salt: Uint8Array; ops: number; mem: number }>) => {
	try {
		const { pass, salt, ops, mem } = ev.data;
		const key = await argon2idDirect(pass, salt, ops, mem);
		(self as unknown as Worker).postMessage({ key });
	} catch (e) {
		(self as unknown as Worker).postMessage({ error: e instanceof Error ? e.message : 'failed' });
	}
};
