import { describe, it, expect } from 'vitest';
import { validateBaseUrl } from '$lib/util/url';

describe('validateBaseUrl (custom provider)', () => {
	it('accepts https URLs, including localhost over https', () => {
		for (const u of ['https://api.example.com/v1', 'https://localhost:8443/v1', ' https://x.io ', 'HTTPS://API.EXAMPLE.COM'])
			expect(validateBaseUrl(u), u).toBeNull();
	});
	it('rejects plain http to remote hosts with a clear message', () => {
		for (const u of ['http://api.example.com/v1', 'http://10.0.0.5:11434/v1', 'http://192.168.1.2/v1'])
			expect(validateBaseUrl(u), u).toMatch(/https/i);
	});
	it('accepts plain http only for a model on the server itself (loopback)', () => {
		for (const u of ['http://localhost:11434/v1', 'http://127.0.0.1/v1', 'http://[::1]:8080/v1'])
			expect(validateBaseUrl(u), u).toBeNull();
		expect(validateBaseUrl('http://localhost:11434/v1?x=1')).toMatch(/query/i);
	});
	it('rejects empty, malformed, non-http(s) and credential-bearing URLs', () => {
		expect(validateBaseUrl('')).toMatch(/needs a base url/i);
		expect(validateBaseUrl('api.example.com/v1')).toMatch(/full url/i);
		expect(validateBaseUrl('ftp://x.example.com')).toMatch(/full url/i);
		expect(validateBaseUrl('javascript:alert(1)')).toMatch(/full url/i);
		expect(validateBaseUrl('https://user:pw@x.example.com')).toMatch(/credentials/i);
	});
});
