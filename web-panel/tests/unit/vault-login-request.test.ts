import { describe, expect, it } from 'vitest';
import { defaultLoginLabel, isVaultLoginRequest, loginAnswerText, SKIP_ANSWER } from '$lib/vault/login-request';

describe('login request card', () => {
	it('answer text carries only the item id and label, never a password', () => {
		const t = loginAnswerText('it_123', 'Proton - work');
		expect(t).toBe('{"vault_item_id":"it_123","label":"Proton - work"}');
		expect(Object.keys(JSON.parse(t)).sort()).toEqual(['label', 'vault_item_id']);
		expect(t).not.toMatch(/password|secret|totp/i);
		expect(SKIP_ANSWER).toBe('skip');
	});
	it('picks the login card only for form === vault_login with an origin', () => {
		expect(isVaultLoginRequest({ kind: 'clarify', form: 'vault_login', origin: 'https://proton.me' })).toBe(true);
		expect(isVaultLoginRequest({ kind: 'clarify' })).toBe(false);
		expect(isVaultLoginRequest({ kind: 'clarify', form: 'vault_login' })).toBe(false);
		expect(isVaultLoginRequest({ kind: 'approval', form: 'vault_login', origin: 'https://x.io' })).toBe(false);
		expect(isVaultLoginRequest({ kind: 'clarify', form: 'other' as string, origin: 'https://x.io' })).toBe(false);
		expect(isVaultLoginRequest(null)).toBe(false);
	});
	it('default name is the suggestion, else the host', () => {
		expect(defaultLoginLabel({ origin: 'https://proton.me', suggested_label: ' Proton - work ' })).toBe('Proton - work');
		expect(defaultLoginLabel({ origin: 'https://proton.me:8443' })).toBe('proton.me');
	});
});

import { cleanSuggestedLabel, isLookalikeHost, splitHost } from '$lib/vault/login-request';

describe('login request anti-phishing helpers', () => {
	it('strips URLs from the suggested label', () => {
		expect(cleanSuggestedLabel('Proton https://evil.example/login work')).toBe('Proton work');
		expect(cleanSuggestedLabel('<b>www.paypal.com</b>')).toBe('b');
		expect(defaultLoginLabel({ origin: 'https://proton.me', suggested_label: 'https://paypal.com' })).toBe('proton.me');
	});
	it('flags punycode and non-ascii hosts', () => {
		expect(isLookalikeHost('xn--pypal-4ve.com')).toBe(true);
		expect(isLookalikeHost('sub.xn--80ak6aa92e.com')).toBe(true);
		expect(isLookalikeHost('pаypal.com')).toBe(true);
		expect(isLookalikeHost('proton.me')).toBe(false);
	});
	it('splits the registrable domain', () => {
		expect(splitHost('mail.proton.me')).toEqual({ rest: 'mail.', domain: 'proton.me' });
		expect(splitHost('proton.me')).toEqual({ rest: '', domain: 'proton.me' });
		expect(splitHost('www.bbc.co.uk')).toEqual({ rest: 'www.', domain: 'bbc.co.uk' });
		expect(splitHost('localhost')).toEqual({ rest: '', domain: 'localhost' });
	});
});
