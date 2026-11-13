// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { base32Decode, generatePassword, parseTotpSecret, passphraseStrength, totpCode } from '$lib/vault/util';

describe('totp', () => {
	// RFC 6238 appendix B, SHA-1, secret "12345678901234567890"
	const secret = 'GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ';
	it('matches the RFC 6238 vectors (6 digits)', async () => {
		expect((await totpCode(secret, 59_000)).code).toBe('287082');
		expect((await totpCode(secret, 1111111109_000)).code).toBe('081804');
		expect((await totpCode(secret, 1234567890_000)).code).toBe('005924');
		expect((await totpCode(secret, 59_000)).remaining).toBe(1);
	});
	it('parses otpauth URIs', () => {
		const p = parseTotpSecret(`otpauth://totp/Shop:bob?secret=${secret}&digits=8&period=60&algorithm=SHA256`);
		expect([p.digits, p.period, p.algorithm]).toEqual([8, 60, 'SHA-256']);
		expect(base32Decode('JBSWY3DPEHPK3PXP').length).toBe(10);
		expect(() => parseTotpSecret('not base32 !')).toThrow();
	});
});

describe('generator and strength', () => {
	it('generates passwords of the requested length with every class', () => {
		for (let i = 0; i < 50; i++) {
			const p = generatePassword({ length: 20 });
			expect(p).toHaveLength(20);
			expect(p).toMatch(/[a-z]/);
			expect(p).toMatch(/[A-Z]/);
			expect(p).toMatch(/[0-9]/);
			expect(p).toMatch(/[^A-Za-z0-9]/);
		}
		expect(generatePassword({ length: 16, symbols: false })).toMatch(/^[A-Za-z0-9]{16}$/);
		expect(generatePassword()).not.toBe(generatePassword());
	});
	it('rates passphrases and enforces the 12 character floor', () => {
		expect(passphraseStrength('').score).toBe(0);
		const short = passphraseStrength('Xk9#mQ2$vL');
		expect(short.tooShort).toBe(true);
		expect(short.score).toBeLessThanOrEqual(1);
		expect(passphraseStrength('password1234').score).toBeLessThanOrEqual(1);
		expect(passphraseStrength('aaaaaaaaaaaaaaaa').score).toBeLessThanOrEqual(1);
		expect(passphraseStrength('correct horse battery staple').score).toBeGreaterThanOrEqual(3);
		expect(passphraseStrength('Tr0ub4dor&3-xylophone-Plum').score).toBe(4);
	});
});
