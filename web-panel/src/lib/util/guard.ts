// Pure route-guard logic (used by routes/+layout.svelte, unit-tested in isolation).
// Legal / trust pages in routes/(legal) are public too: the landing footer links to them.
export const LEGAL_PATHS = [
	'/privacy',
	'/terms',
	'/cookies',
	'/data-retention',
	'/acceptable-use',
	'/security',
	'/subprocessors',
	'/what-synus-does'
];
// /dev/kit is the static design-system kit (no data, no API calls).
export const PUBLIC_PATHS = ['/', '/login', '/signup', '/dev/kit', ...LEGAL_PATHS];
// Onboarding is optional: signed-in users land in the app and may open /onboarding any time
// until they have finished it (after that it bounces to /chat). It is never forced.
const AUTH_ONLY_REDIRECT = ['/login', '/signup'];

export interface GuardState {
	status: 'loading' | 'anon' | 'authed';
	onboardingDone: boolean;
	/** is_admin from /api/me; /admin is for admins only */
	isAdmin?: boolean;
}

// /t/{link}: public read-only page of a shared bot template (works logged out)
const isPublic = (path: string) => PUBLIC_PATHS.includes(path) || /^\/t\/[^/]+$/.test(path);
const isAdminPath = (path: string) => path === '/admin' || path.startsWith('/admin/');
const bounced = (s: GuardState, path: string) =>
	AUTH_ONLY_REDIRECT.includes(path) || (path === '/onboarding' && s.onboardingDone);

/** Where to send the user (replaceState), or null to stay put. */
export function guardRedirect(s: GuardState, path: string): string | null {
	if (s.status === 'loading') return null;
	if (s.status === 'anon') return isPublic(path) ? null : '/login';
	if (isAdminPath(path) && !s.isAdmin) return '/chat';
	return bounced(s, path) ? '/chat' : null;
}

/** Whether the page for `path` may render for this state (otherwise a spinner shows). */
export function guardReady(s: GuardState, path: string): boolean {
	if (s.status === 'loading') return false;
	if (s.status === 'anon') return isPublic(path);
	return !bounced(s, path) && !(isAdminPath(path) && !s.isAdmin);
}
