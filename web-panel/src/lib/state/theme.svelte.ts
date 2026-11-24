export type Theme = 'dark' | 'light';

/** Browser chrome colour (meta theme-color) per theme: the --bg of each. app.html's inline
 *  pre-paint script repeats these two values because it cannot import this module. */
export const THEME_COLOR: Record<Theme, string> = { dark: '#131211', light: '#f9f8f7' };

const KEY = 'synus.theme';

/** The theme to use when nothing is saved: follow the OS. */
export function systemTheme(): Theme {
	try {
		return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
	} catch {
		return 'dark';
	}
}

function apply(t: Theme) {
	document.documentElement.setAttribute('data-theme', t);
	document.querySelector('meta[name="theme-color"]')?.setAttribute('content', THEME_COLOR[t]);
}

class ThemeState {
	value = $state<Theme>('dark');

	init() {
		// app.html already applied the saved theme (or the OS one on a first visit);
		// read it back, and only fall back to the OS if the attribute is somehow missing.
		let saved: string | null = null;
		try {
			saved = localStorage.getItem(KEY);
		} catch {
			/* ignore */
		}
		const attr = document.documentElement.getAttribute('data-theme');
		const t: Theme =
			saved === 'light' || saved === 'dark'
				? saved
				: attr === 'light' || attr === 'dark'
					? attr
					: systemTheme();
		this.value = t;
		apply(t);
	}
	/** User choice: applied and saved. */
	set(t: Theme) {
		this.value = t;
		apply(t);
		try {
			localStorage.setItem(KEY, t);
		} catch {
			/* ignore */
		}
	}
	toggle() {
		this.set(this.value === 'dark' ? 'light' : 'dark');
	}
}

export const theme = new ThemeState();
