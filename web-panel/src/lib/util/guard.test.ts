import { describe, expect, it } from 'vitest';
import { guardReady, guardRedirect } from './guard';

describe('guard: shared template links', () => {
	it('/t/{link} is public for logged-out visitors', () => {
		const anon = { status: 'anon', onboardingDone: false } as const;
		expect(guardRedirect(anon, '/t/abc123')).toBeNull();
		expect(guardReady(anon, '/t/abc123')).toBe(true);
		expect(guardRedirect(anon, '/t')).toBe('/login');
		expect(guardRedirect(anon, '/t/a/b')).toBe('/login');
		expect(guardRedirect(anon, '/templates')).toBe('/login');
	});
	it('logged-in users can open it too', () => {
		const authed = { status: 'authed', onboardingDone: true } as const;
		expect(guardRedirect(authed, '/t/abc123')).toBeNull();
		expect(guardReady(authed, '/t/abc123')).toBe(true);
	});
});
