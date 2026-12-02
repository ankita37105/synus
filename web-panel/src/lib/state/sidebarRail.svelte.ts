// Desktop sidebar collapsed to the avatar rail (remembered in localStorage).
const KEY = 'synus.sidebar.rail';

function load(): boolean {
	try {
		return typeof localStorage !== 'undefined' && localStorage.getItem(KEY) === '1';
	} catch {
		return false;
	}
}

class SidebarRail {
	on = $state(load());
	set(v: boolean) {
		this.on = v;
		try {
			localStorage.setItem(KEY, v ? '1' : '0');
		} catch {
			/* private mode */
		}
	}
}

export const sidebarRail = new SidebarRail();
