// Settings overlay state. The URL is the source of truth, so Back, reload and deep links all work:
//   - opening pushes a shallow history entry (`?settings=<section>` + page.state)
//   - switching sections replaces that entry
//   - closing goes Back when we pushed the entry, otherwise replaces the URL without the param
//   - loading a URL that already has `?settings=` opens the overlay (page.state is empty then)
import { pushState, replaceState } from '$app/navigation';
import { page } from '$app/state';
import { isSectionId, type SectionId } from '$lib/components/settings/registry';
import { legacyPathSection, sectionFromParam, settingsUrl, SETTINGS_PARAM } from './settings-url';

export { sectionFromParam, settingsUrl, legacyPathSection, SETTINGS_PARAM };

const here = () => ({ pathname: location.pathname, search: location.search, hash: location.hash });

class SettingsState {
	/** phones: show the section list instead of a pane */
	listFirst = $state(false);
	private last = $state<SectionId>('general');

	/** the open section, or null when closed */
	private get current(): SectionId | null {
		const st = page.state.settings;
		if (st !== undefined) return st === '' ? null : sectionFromParam(st);
		return sectionFromParam(page.url.searchParams.get(SETTINGS_PARAM));
	}
	get open(): boolean {
		return this.current !== null;
	}
	/** the open section (the last one while the closing animation plays) */
	get section(): SectionId {
		return this.current ?? this.last;
	}
	/** remember the section so the closing animation does not flash another one */
	remember() {
		const c = this.current;
		if (c) this.last = c;
	}

	/** Open Settings (on a section, or on the list on phones when none is given). */
	openSettings(section?: SectionId | string) {
		const target = isSectionId(section) ? section : 'general';
		this.listFirst = section === undefined;
		const url = settingsUrl(here(), target);
		if (this.open) {
			replaceState(url, { settings: target, settingsPushed: !!page.state.settingsPushed });
		} else {
			pushState(url, { settings: target, settingsPushed: true });
		}
	}

	closeSettings() {
		if (!this.open) return;
		if (page.state.settingsPushed) {
			history.back();
		} else {
			replaceState(settingsUrl(here(), null), { settings: '' });
		}
	}
}

export const settings = new SettingsState();
export const openSettings = (section?: SectionId | string) => settings.openSettings(section);
export const closeSettings = () => settings.closeSettings();

/** Ctrl/Cmd+, opens Settings. Returns true when handled. */
export function settingsShortcut(e: KeyboardEvent): boolean {
	if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key === ',') {
		e.preventDefault();
		if (!settings.open) openSettings('general');
		return true;
	}
	return false;
}

/**
 * Capture-phase click handler: a plain click on any link to /settings/* opens the overlay on that
 * section instead of navigating away. Modified clicks and new-tab links keep their normal behaviour
 * (the old routes redirect to the same section).
 */
export function settingsLinkClick(e: MouseEvent) {
	if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
	const a = (e.target as Element | null)?.closest?.('a[href]') as HTMLAnchorElement | null;
	if (!a || (a.target && a.target !== '_self') || a.hasAttribute('download')) return;
	let u: URL;
	try {
		u = new URL(a.href, location.href);
	} catch {
		return;
	}
	if (u.origin !== location.origin) return;
	const section = legacyPathSection(u.pathname);
	if (!section) return;
	e.preventDefault();
	openSettings(section);
}
