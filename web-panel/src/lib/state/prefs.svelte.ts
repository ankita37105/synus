// Non-secret composer preferences (selected server / project / model / mode) and UI flags.
// Stored in localStorage; contains ids only, never any secret value.
import type { Mode } from '$lib/api/types';

const KEY = 'synus.prefs';

class Prefs {
	/** a server id, "cloud" (Synus cloud) or "auto" (best available) */
	serverId = $state('auto');
	secretId = $state('');
	/** the chosen model name of a key that offers several */
	model = $state('');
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
			this.model = p.model ?? '';
			// Team is no longer a composer choice: subagents are used automatically when they help
			this.mode = (p.mode as string) === 'team' ? 'deep' : (p.mode ?? 'fast');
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
					model: this.model,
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
