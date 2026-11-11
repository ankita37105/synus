// Active announcements from GET /api/announcements, plus which ones this browser dismissed.
// Bodies are plain text from the hub: always rendered as text, never as HTML.
import { api, type Announcement } from '$lib/api';

export const DISMISSED_KEY = 'synus.announcements.dismissed';

function loadDismissed(): string[] {
	try {
		const raw = JSON.parse(localStorage.getItem(DISMISSED_KEY) ?? '[]') as unknown;
		return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : [];
	} catch {
		return [];
	}
}

class Announcements {
	items = $state<Announcement[]>([]);
	dismissed = $state<string[]>([]);

	get visible(): Announcement[] {
		return this.items.filter((a) => a.active && !this.dismissed.includes(a.id));
	}

	init() {
		this.dismissed = loadDismissed();
	}

	async load() {
		try {
			this.items = await api.announcements();
			// forget dismissals for announcements that no longer exist
			const ids = new Set(this.items.map((a) => a.id));
			const kept = this.dismissed.filter((id) => ids.has(id));
			if (kept.length !== this.dismissed.length) this.persist(kept);
		} catch {
			/* a banner is never worth an error toast */
		}
	}

	dismiss(id: string) {
		if (!this.dismissed.includes(id)) this.persist([...this.dismissed, id]);
	}

	reset() {
		this.items = [];
	}

	private persist(ids: string[]) {
		this.dismissed = ids;
		try {
			localStorage.setItem(DISMISSED_KEY, JSON.stringify(ids));
		} catch {
			/* storage unavailable: dismissal lasts for this tab */
		}
	}
}

export const announcements = new Announcements();
announcements.init();
