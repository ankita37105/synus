// Encoding rules from PVAULT-CRYPTO section 0: URL-safe base64 without padding, strict.
import { sodiumNow } from './sodium';

export class VaultError extends Error {
	code: string;
	constructor(code: string, message: string) {
		super(message);
		this.name = 'VaultError';
		this.code = code;
	}
}

const B64_RE = /^[A-Za-z0-9_-]*$/;

export function b64e(bytes: Uint8Array): string {
	const s = sodiumNow();
	return s.to_base64(bytes, s.base64_variants.URLSAFE_NO_PADDING);
}

/** Strict decode: rejects `+`, `/`, `=`, whitespace and non-canonical trailing bits. */
export function b64d(text: string): Uint8Array {
	if (typeof text !== 'string' || !B64_RE.test(text) || text.length % 4 === 1)
		throw new VaultError('bad_base64', 'Invalid base64 value.');
	const s = sodiumNow();
	let out: Uint8Array;
	try {
		out = s.from_base64(text, s.base64_variants.URLSAFE_NO_PADDING);
	} catch {
		throw new VaultError('bad_base64', 'Invalid base64 value.');
	}
	if (b64e(out) !== text) throw new VaultError('bad_base64', 'Non-canonical base64 value.');
	return out;
}

export const utf8 = (t: string): Uint8Array => new TextEncoder().encode(t);
export const fromUtf8 = (b: Uint8Array): string => new TextDecoder('utf-8', { fatal: true }).decode(b);

export function concat(...parts: Uint8Array[]): Uint8Array {
	const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
	let o = 0;
	for (const p of parts) {
		out.set(p, o);
		o += p.length;
	}
	return out;
}

const ID_RE = /^[A-Za-z0-9_-]{22}$/;
export const isId = (id: string) => ID_RE.test(id);
/** Client generated id: B64(randombytes(16)), 22 chars. */
export function newId(): string {
	return b64e(crypto.getRandomValues(new Uint8Array(16)));
}

/** Canonical JSON (spec 6): sorted keys at every level, no whitespace, integers only. */
export function canonicalJson(v: unknown): string {
	if (v === null) return 'null';
	if (typeof v === 'boolean') return v ? 'true' : 'false';
	if (typeof v === 'number') {
		if (!Number.isSafeInteger(v)) throw new VaultError('bad_json', 'Canonical JSON allows integers only.');
		return String(v);
	}
	if (typeof v === 'string') return JSON.stringify(v);
	if (Array.isArray(v)) return `[${v.map(canonicalJson).join(',')}]`;
	if (typeof v === 'object') {
		const o = v as Record<string, unknown>;
		const keys = Object.keys(o)
			.filter((k) => o[k] !== undefined)
			.sort((a, b) => {
				const x = utf8(a);
				const y = utf8(b);
				for (let i = 0; i < Math.min(x.length, y.length); i++) if (x[i] !== y[i]) return x[i]! - y[i]!;
				return x.length - y.length;
			});
		return `{${keys.map((k) => `${JSON.stringify(k)}:${canonicalJson(o[k])}`).join(',')}}`;
	}
	throw new VaultError('bad_json', 'Unsupported value in canonical JSON.');
}

// ---------- origins ----------

/** normOrigin (spec 0). Throws on anything that is not a clean https origin (or localhost http). */
export function normOrigin(input: string): string {
	let u: URL;
	try {
		u = new URL(input);
	} catch {
		throw new VaultError('bad_origin', 'That is not a valid web address.');
	}
	const host = u.hostname.toLowerCase(); // WHATWG URL already punycodes the host
	const localOk = host === 'localhost' || host === '127.0.0.1' || host === '[::1]';
	if (u.protocol !== 'https:' && !(u.protocol === 'http:' && localOk))
		throw new VaultError('bad_origin', 'Only https:// addresses can be used.');
	if (!host) throw new VaultError('bad_origin', 'That is not a valid web address.');
	const defaultPort = u.protocol === 'https:' ? '443' : '80';
	const port = u.port && u.port !== defaultPort ? `:${u.port}` : '';
	return `${u.protocol}//${host}${port}`;
}

/** Be forgiving in forms: add https:// when the user typed a bare host. */
export function originFromInput(input: string): string {
	const t = input.trim();
	return normOrigin(/^[a-z][a-z0-9+.-]*:\/\//i.test(t) ? t : `https://${t}`);
}

// ---------- Crockford base32 ----------

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

export function crockfordEncode(bytes: Uint8Array): string {
	let bits = 0;
	let value = 0;
	let out = '';
	for (const b of bytes) {
		value = (value << 8) | b;
		bits += 8;
		while (bits >= 5) {
			out += CROCKFORD[(value >>> (bits - 5)) & 31];
			bits -= 5;
		}
		value &= (1 << bits) - 1;
	}
	if (bits > 0) out += CROCKFORD[(value << (5 - bits)) & 31];
	return out;
}

export function crockfordDecode(text: string): Uint8Array {
	const out: number[] = [];
	let bits = 0;
	let value = 0;
	for (const ch of text) {
		const i = CROCKFORD.indexOf(ch);
		if (i < 0) throw new VaultError('bad_code', 'That code has an invalid character.');
		value = (value << 5) | i;
		bits += 5;
		if (bits >= 8) {
			out.push((value >>> (bits - 8)) & 255);
			bits -= 8;
			value &= (1 << bits) - 1;
		}
	}
	return Uint8Array.from(out);
}
