// Which sidebar groups are open: each project, the Projects group and "Other bots". Remembered in
// localStorage. A key that was never toggled has no entry, so the caller picks the default.
export const PROJECTS_KEY = 'synus.sidebar.projects';

function load(): Record<string, boolean> {
	try {
		const v = JSON.parse(globalThis.localStorage?.getItem(PROJECTS_KEY) ?? '{}');
		return v && typeof v === 'object' ? v : {};
	} catch {
		return {};
	}
}

class SidebarProjects {
	open = $state<Record<string, boolean>>(load());

	isOpen(key: string, dflt: boolean): boolean {
		return this.open[key] ?? dflt;
	}
	toggle(key: string, dflt: boolean): void {
		this.open = { ...this.open, [key]: !this.isOpen(key, dflt) };
		try {
			globalThis.localStorage?.setItem(PROJECTS_KEY, JSON.stringify(this.open));
		} catch {
			/* ignore */
		}
	}
}

export const sidebarProjects = new SidebarProjects();
