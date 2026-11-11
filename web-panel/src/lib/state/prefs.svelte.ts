// Non-secret composer preferences (selected server / project / model / mode) and UI flags.
// Stored in localStorage; contains ids only, never any secret value.
import type { Mode } from '$lib/api/types';

const KEY = 'synus.prefs';

class Prefs {
	/** a server id or "auto" (best available) */
	serverId = $state('auto');
	secretId = $state('');
	mode = $state<Mode>('fast');
	/** the setup checklist was dismissed after everything was done */
	setupDismissed = $state(false);
	/** the checklist has been shown while something was still missing */
	setupSeenIncomplete = $state(false);

	constructor() {
		if (typeof localStorage === 'undefined') return;
		try {
			const p = JSON.parse(localStorage.getItem(KEY) ?? '{}') as Partial<Prefs>;
			this.serverId = p.serverId || 'auto';
			this.secretId = p.secretId ?? '';
			this.mode = p.mode ?? 'fast';
			this.setupDismissed = !!p.setupDismissed;
			this.setupSeenIncomplete = !!p.setupSeenIncomplete;
		} catch {
			/* ignore */
		}
	}
	save() {
		try {
			localStorage.setItem(
				KEY,
				JSON.stringify({
					serverId: this.serverId,
					secretId: this.secretId,
					mode: this.mode,
					setupDismissed: this.setupDismissed,
					setupSeenIncomplete: this.setupSeenIncomplete
				})
			);
		} catch {
			/* ignore */
		}
	}
}

export const prefs = new Prefs();
