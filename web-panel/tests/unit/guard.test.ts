import { describe, it, expect } from 'vitest';
import { guardReady, guardRedirect, type GuardState } from '$lib/util/guard';

const loading: GuardState = { status: 'loading', onboardingDone: false };
const anon: GuardState = { status: 'anon', onboardingDone: false };
const fresh: GuardState = { status: 'authed', onboardingDone: false };
const done: GuardState = { status: 'authed', onboardingDone: true };

describe('route guard', () => {
	it('does nothing while loading and renders nothing', () => {
		for (const p of ['/', '/chat', '/onboarding']) {
			expect(guardRedirect(loading, p)).toBeNull();
			expect(guardReady(loading, p)).toBe(false);
		}
	});

	it('anonymous users may only see public pages', () => {
		for (const p of ['/', '/login', '/signup']) {
			expect(guardRedirect(anon, p)).toBeNull();
			expect(guardReady(anon, p)).toBe(true);
		}
		for (const p of ['/chat', '/chat/abc', '/settings/env', '/onboarding', '/servers']) {
			expect(guardRedirect(anon, p)).toBe('/login');
			expect(guardReady(anon, p)).toBe(false);
		}
	});

	it('authed users without onboarding are funnelled to /onboarding', () => {
		for (const p of ['/', '/chat', '/login', '/signup', '/settings']) {
			expect(guardRedirect(fresh, p)).toBe('/onboarding');
			expect(guardReady(fresh, p)).toBe(false);
		}
		expect(guardRedirect(fresh, '/onboarding')).toBeNull();
		expect(guardReady(fresh, '/onboarding')).toBe(true);
	});

	it('onboarded users are bounced off auth/onboarding pages and may use the app', () => {
		for (const p of ['/onboarding', '/login', '/signup']) {
			expect(guardRedirect(done, p)).toBe('/chat');
			expect(guardReady(done, p)).toBe(false);
		}
		for (const p of ['/', '/chat', '/chat/x', '/settings/env', '/servers']) {
			expect(guardRedirect(done, p)).toBeNull();
			expect(guardReady(done, p)).toBe(true);
		}
	});

	it('/admin is only for admins: everyone else is sent to /chat and never rendered it', () => {
		const admin: GuardState = { ...done, isAdmin: true };
		const user: GuardState = { ...done, isAdmin: false };
		for (const p of ['/admin', '/admin/users']) {
			expect(guardRedirect(admin, p)).toBeNull();
			expect(guardReady(admin, p)).toBe(true);
			expect(guardRedirect(user, p)).toBe('/chat');
			expect(guardReady(user, p)).toBe(false);
			expect(guardRedirect(done, p)).toBe('/chat'); // is_admin unknown counts as not admin
			expect(guardRedirect(anon, p)).toBe('/login');
		}
		expect(guardRedirect(user, '/administrator')).toBeNull(); // only the /admin subtree
	});

	it('redirect and ready agree: a redirected path is never rendered', () => {
		for (const s of [loading, anon, fresh, done])
			for (const p of ['/', '/login', '/signup', '/onboarding', '/chat', '/settings', '/admin'])
				if (guardRedirect(s, p)) expect(guardReady(s, p)).toBe(false);
	});
});
