// The bot-first shell's right panel: shown or not, and which tab (docs/DESIGN-SYSTEM.md "Layout").
// One per page; the chat header buttons and the sidebar open it on a tab.
export type ShellTab = 'overview' | 'routines' | 'threads' | 'helpers' | 'files' | 'board' | 'log' | 'settings' | 'live';
const KEY = 'synus.panel';

class ShellPanel {
	open = $state(false);
	tab = $state<ShellTab>('overview');

	constructor() {
		try {
			const raw = typeof localStorage !== 'undefined' ? localStorage.getItem(KEY) : null;
			if (raw) {
				const v = JSON.parse(raw) as { open?: boolean; tab?: ShellTab };
				this.open = !!v.open && typeof matchMedia === 'function' && matchMedia('(min-width: 1024px)').matches;
				if (v.tab && v.tab !== 'helpers') this.tab = v.tab;
			}
		} catch {
			/* ignore */
		}
	}
	private persist() {
		try {
			localStorage.setItem(KEY, JSON.stringify({ open: this.open, tab: this.tab }));
		} catch {
			/* ignore */
		}
	}
	show(tab: ShellTab) {
		this.tab = tab;
		this.open = true;
		this.persist();
	}
	toggle(tab?: ShellTab) {
		if (this.open && (!tab || tab === this.tab)) this.close();
		else this.show(tab ?? this.tab);
	}
	close() {
		this.open = false;
		this.persist();
	}
	setTab(tab: ShellTab) {
		this.tab = tab;
		this.persist();
	}
}

export const shellPanel = new ShellPanel();
