// Small helpers used by the vault UI: password generator, strength meter, TOTP, QR.

// ---------- password generator ----------

export interface GenOpts {
	length?: number;
	symbols?: boolean;
}
const LOWER = 'abcdefghijkmnopqrstuvwxyz';
const UPPER = 'ABCDEFGHJKLMNPQRSTUVWXYZ';
const DIGITS = '23456789';
const SYMBOLS = '!@#$%^&*-_=+?';

function randomInt(max: number): number {
	// rejection sampling: no modulo bias
	const limit = Math.floor(0x100000000 / max) * max;
	const buf = new Uint32Array(1);
	for (;;) {
		crypto.getRandomValues(buf);
		if (buf[0]! < limit) return buf[0]! % max;
	}
}
export function generatePassword({ length = 20, symbols = true }: GenOpts = {}): string {
	const sets = [LOWER, UPPER, DIGITS, ...(symbols ? [SYMBOLS] : [])];
	const all = sets.join('');
	const chars = sets.map((s) => s[randomInt(s.length)]!);
	while (chars.length < length) chars.push(all[randomInt(all.length)]!);
	for (let i = chars.length - 1; i > 0; i--) {
		const j = randomInt(i + 1);
		[chars[i], chars[j]] = [chars[j]!, chars[i]!];
	}
	return chars.join('');
}

// ---------- strength ----------

export interface Strength {
	/** 0 (very weak) .. 4 (strong) */
	score: 0 | 1 | 2 | 3 | 4;
	label: string;
	bits: number;
	tooShort: boolean;
}
const COMMON = ['password', 'passw0rd', 'letmein', 'qwerty', 'iloveyou', 'admin', 'welcome', '123456', 'abcdef', 'synus', 'monkey', 'dragon'];

/** Rough entropy estimate: charset size x length, minus penalties for repeats, runs and common words. */
export function passphraseStrength(p: string, min = 12): Strength {
	const chars = [...p];
	const len = chars.length;
	if (!len) return { score: 0, label: 'Enter a passphrase', bits: 0, tooShort: true };
	let pool = 0;
	if (/[a-z]/.test(p)) pool += 26;
	if (/[A-Z]/.test(p)) pool += 26;
	if (/[0-9]/.test(p)) pool += 10;
	if (/[^A-Za-z0-9\s]/.test(p)) pool += 32;
	if (/\s/.test(p)) pool += 1;
	if (/[^\x00-\x7f]/.test(p)) pool += 64;
	let bits = len * Math.log2(Math.max(pool, 2));
	const uniq = new Set(chars).size;
	bits *= Math.min(1, 0.4 + uniq / len / 1.4);
	if (/(.)\1{2,}/.test(p)) bits -= 8;
	if (/(0123|1234|2345|3456|4567|5678|6789|abcd|bcde|cdef|qwer|asdf|zxcv)/i.test(p)) bits -= 10;
	for (const w of COMMON) if (p.toLowerCase().includes(w)) bits -= 14;
	// several space separated words are what we want people to use
	const words = p.trim().split(/\s+/).filter((w) => w.length > 2).length;
	if (words >= 4) bits += 8;
	bits = Math.max(0, Math.round(bits));
	const tooShort = len < min;
	let score: Strength['score'] = bits < 35 ? 0 : bits < 50 ? 1 : bits < 65 ? 2 : bits < 85 ? 3 : 4;
	if (tooShort) score = Math.min(score, 1) as Strength['score'];
	const label = tooShort ? `Use at least ${min} characters` : ['Very weak', 'Weak', 'Okay', 'Good', 'Strong'][score]!;
	return { score, label, bits, tooShort };
}

// ---------- TOTP (RFC 6238, SHA-1, 6 digits, 30 s) ----------

const B32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
export function base32Decode(text: string): Uint8Array {
	const t = text.replace(/[\s=-]/g, '').toUpperCase();
	let bits = 0;
	let value = 0;
	const out: number[] = [];
	for (const ch of t) {
		const i = B32.indexOf(ch);
		if (i < 0) throw new Error('Invalid base32 secret');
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

export interface TotpParams {
	secret: Uint8Array;
	digits: number;
	period: number;
	algorithm: 'SHA-1' | 'SHA-256' | 'SHA-512';
}
/** Accepts a bare base32 secret or an otpauth:// URI. */
export function parseTotpSecret(input: string): TotpParams {
	const t = input.trim();
	if (/^otpauth:\/\//i.test(t)) {
		const u = new URL(t);
		const secret = u.searchParams.get('secret');
		if (!secret) throw new Error('The otpauth link has no secret.');
		const alg = (u.searchParams.get('algorithm') || 'SHA1').toUpperCase().replace('SHA', 'SHA-').replace('SHA--', 'SHA-');
		return {
			secret: base32Decode(secret),
			digits: Number(u.searchParams.get('digits') || 6),
			period: Number(u.searchParams.get('period') || 30),
			algorithm: (['SHA-1', 'SHA-256', 'SHA-512'].includes(alg) ? alg : 'SHA-1') as TotpParams['algorithm']
		};
	}
	return { secret: base32Decode(t), digits: 6, period: 30, algorithm: 'SHA-1' };
}

export async function totpCode(input: string | TotpParams, nowMs = Date.now()): Promise<{ code: string; remaining: number }> {
	const p = typeof input === 'string' ? parseTotpSecret(input) : input;
	const counter = Math.floor(nowMs / 1000 / p.period);
	const msg = new Uint8Array(8);
	new DataView(msg.buffer).setBigUint64(0, BigInt(counter));
	const key = await crypto.subtle.importKey('raw', p.secret as BufferSource, { name: 'HMAC', hash: p.algorithm }, false, ['sign']);
	const mac = new Uint8Array(await crypto.subtle.sign('HMAC', key, msg as BufferSource));
	const off = mac[mac.length - 1]! & 15;
	const bin = ((mac[off]! & 0x7f) << 24) | (mac[off + 1]! << 16) | (mac[off + 2]! << 8) | mac[off + 3]!;
	const code = String(bin % 10 ** p.digits).padStart(p.digits, '0');
	return { code, remaining: p.period - (Math.floor(nowMs / 1000) % p.period) };
}

/** otpauth:// URI -> PNG data URL (QR library is loaded only when the 2FA card needs it). */
export async function qrDataUrl(text: string): Promise<string> {
	const QR = await import('qrcode');
	return QR.toDataURL(text, { margin: 1, width: 192, color: { dark: '#000000', light: '#ffffff' } });
}

// ---------- misc ----------

export function describeDevice(): string {
	const ua = typeof navigator !== 'undefined' ? navigator.userAgent : '';
	const browser = /Edg\//.test(ua) ? 'Edge' : /OPR\//.test(ua) ? 'Opera' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : 'Browser';
	const os = /Windows/.test(ua) ? 'Windows' : /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Mac OS X/.test(ua) ? 'macOS' : /Linux/.test(ua) ? 'Linux' : 'this device';
	return `${browser} on ${os}`;
}

export async function copyText(text: string): Promise<boolean> {
	try {
		await navigator.clipboard.writeText(text);
		return true;
	} catch {
		return false;
	}
}

export function downloadText(filename: string, text: string) {
	const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }));
	const a = document.createElement('a');
	a.href = url;
	a.download = filename;
	a.click();
	setTimeout(() => URL.revokeObjectURL(url), 1000);
}
