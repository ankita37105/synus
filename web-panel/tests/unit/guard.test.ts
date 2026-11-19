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
		for (const p of ['/chat', '/chat/abc', '/settings/env', '/onboarding', '/servers', '/projects']) {
			expect(guardRedirect(anon, p)).toBe('/login');
			expect(guardReady(anon, p)).toBe(false);
		}
	});

	it('legal pages are public for anonymous and signed-in users', () => {
		for (const p of ['/privacy', '/terms', '/cookies', '/data-retention', '/acceptable-use', '/security', '/subprocessors', '/what-synus-does']) {
			expect(guardRedirect(anon, p)).toBeNull();
			expect(guardReady(anon, p)).toBe(true);
			expect(guardRedirect(done, p)).toBeNull();
			expect(guardReady(done, p)).toBe(true);
		}
	});

	it('never forces /onboarding: users with unfinished setup land in the app', () => {
		for (const p of ['/', '/chat', '/chat/x', '/settings', '/settings/servers', '/servers', '/projects', '/activity']) {
			expect(guardRedirect(fresh, p)).toBeNull();
			expect(guardReady(fresh, p)).toBe(true);
		}
	});

	it('unfinished setup may still open /onboarding on purpose; auth pages bounce to /chat', () => {
		expect(guardRedirect(fresh, '/onboarding')).toBeNull();
		expect(guardReady(fresh, '/onboarding')).toBe(true);
		for (const p of ['/login', '/signup']) {
			expect(guardRedirect(fresh, p)).toBe('/chat');
			expect(guardReady(fresh, p)).toBe(false);
		}
	});

	it('finished setup is bounced off auth/onboarding pages and may use the app', () => {
		for (const p of ['/onboarding', '/login', '/signup']) {
			expect(guardRedirect(done, p)).toBe('/chat');
			expect(guardReady(done, p)).toBe(false);
		}
		for (const p of ['/', '/chat', '/chat/x', '/settings/env', '/servers', '/projects']) {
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
			expect(guardRedirect(fresh, p)).toBe('/chat'); // same with unfinished setup
			expect(guardRedirect(anon, p)).toBe('/login');
		}
		expect(guardRedirect(user, '/administrator')).toBeNull(); // only the /admin subtree
	});

	it('redirect and ready agree: a redirected path is never rendered', () => {
		for (const s of [loading, anon, fresh, done])
			for (const p of ['/', '/login', '/signup', '/onboarding', '/chat', '/settings', '/projects', '/admin'])
				if (guardRedirect(s, p)) expect(guardReady(s, p)).toBe(false);
	});
});
