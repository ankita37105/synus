// Pure route-guard logic (used by routes/+layout.svelte, unit-tested in isolation).
export const PUBLIC_PATHS = ['/', '/login', '/signup'];
const AUTH_ONLY_REDIRECT = ['/onboarding', '/login', '/signup'];

export interface GuardState {
	status: 'loading' | 'anon' | 'authed';
	onboardingDone: boolean;
	/** is_admin from /api/me; /admin is for admins only */
	isAdmin?: boolean;
}

const isAdminPath = (path: string) => path === '/admin' || path.startsWith('/admin/');

/** Where to send the user (replaceState), or null to stay put. */
export function guardRedirect(s: GuardState, path: string): string | null {
	if (s.status === 'loading') return null;
	if (s.status === 'anon') return PUBLIC_PATHS.includes(path) ? null : '/login';
	if (!s.onboardingDone) return path === '/onboarding' ? null : '/onboarding';
	if (isAdminPath(path) && !s.isAdmin) return '/chat';
	return AUTH_ONLY_REDIRECT.includes(path) ? '/chat' : null;
}

/** Whether the page for `path` may render for this state (otherwise a spinner shows). */
export function guardReady(s: GuardState, path: string): boolean {
	if (s.status === 'loading') return false;
	if (s.status === 'anon') return PUBLIC_PATHS.includes(path);
	if (s.onboardingDone) return !AUTH_ONLY_REDIRECT.includes(path) && !(isAdminPath(path) && !s.isAdmin);
	return path === '/onboarding';
}
