// Collapsed state of the left sidebar's sections (menu, agents, chats), remembered in localStorage.
export type SidebarSection = 'menu' | 'agents' | 'chats';
export const SECTIONS_KEY = 'synus.sidebar.sections';

function load(): Partial<Record<SidebarSection, boolean>> {
	try {
		const v = JSON.parse(globalThis.localStorage?.getItem(SECTIONS_KEY) ?? '{}');
		return v && typeof v === 'object' ? v : {};
	} catch {
		return {};
	}
}

class SidebarSections {
	collapsed = $state<Partial<Record<SidebarSection, boolean>>>(load());

	isOpen(s: SidebarSection): boolean {
		return !this.collapsed[s];
	}

	toggle(s: SidebarSection): void {
		this.collapsed = { ...this.collapsed, [s]: this.isOpen(s) };
		try {
			globalThis.localStorage?.setItem(SECTIONS_KEY, JSON.stringify(this.collapsed));
		} catch {
			/* ignore */
		}
	}
}

export const sidebarSections = new SidebarSections();
