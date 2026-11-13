// Pure URL helpers for the Settings overlay (unit-tested; no framework imports).
import { isSectionId, type SectionId } from '$lib/components/settings/registry';

export const SETTINGS_PARAM = 'settings';
const FALLBACK: SectionId = 'general';

/**
 * Section named by a `?settings=` value. null = parameter absent (overlay closed);
 * anything present but unknown (or empty) falls back to General.
 */
export function sectionFromParam(raw: string | null | undefined): SectionId | null {
	if (raw === null || raw === undefined) return null;
	return isSectionId(raw) ? raw : FALLBACK;
}

interface UrlLike {
	pathname: string;
	search: string;
	hash?: string;
}

/** path + query + hash of `current` with `?settings=<section>` set, or removed when section is null. */
export function settingsUrl(current: UrlLike, section: SectionId | null): string {
	const q = new URLSearchParams(current.search);
	if (section) q.set(SETTINGS_PARAM, section);
	else q.delete(SETTINGS_PARAM);
	const s = q.toString();
	return `${current.pathname}${s ? `?${s}` : ''}${current.hash ?? ''}`;
}

/** Old `/settings/<tab>` path -> section (env became the vault). null = not a settings path. */
export function legacyPathSection(pathname: string): SectionId | null {
	const m = /^\/settings(?:\/([^/]*))?\/?$/.exec(pathname);
	if (!m) return null;
	const tab = m[1] ?? '';
	if (tab === 'env') return 'vault';
	if (tab === 'account' || tab === '') return 'general';
	return isSectionId(tab) ? tab : FALLBACK;
}

/** Where an old `/settings/*` URL goes: the chat page with the overlay open, other query params kept. */
export function redirectTarget(url: { search: string }, section: SectionId): string {
	return settingsUrl({ pathname: '/chat', search: url.search }, section);
}
