type Theme = 'dark' | 'light';

class ThemeState {
	value = $state<Theme>('dark');

	init() {
		const attr = document.documentElement.getAttribute('data-theme');
		this.value = attr === 'light' ? 'light' : 'dark';
	}
	set(t: Theme) {
		this.value = t;
		document.documentElement.setAttribute('data-theme', t);
		const meta = document.querySelector('meta[name="theme-color"]');
		meta?.setAttribute('content', t === 'light' ? '#ffffff' : '#0a0a0a');
		try {
			localStorage.setItem('synus.theme', t);
		} catch {
			/* ignore */
		}
	}
	toggle() {
		this.set(this.value === 'dark' ? 'light' : 'dark');
	}
}

export const theme = new ThemeState();
