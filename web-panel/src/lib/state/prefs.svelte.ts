// Non-secret composer preferences (selected server / model / mode). Stored in
// localStorage; contains ids only, never any secret value.
import type { Mode } from '$lib/api/types';

const KEY = 'synus.prefs';

class Prefs {
	nodeId = $state('');
	secretId = $state('');
	mode = $state<Mode>('fast');

	constructor() {
		if (typeof localStorage === 'undefined') return;
		try {
			const p = JSON.parse(localStorage.getItem(KEY) ?? '{}') as Partial<Prefs>;
			this.nodeId = p.nodeId ?? '';
			this.secretId = p.secretId ?? '';
			this.mode = p.mode ?? 'fast';
		} catch {
			/* ignore */
		}
	}
	save() {
		try {
			localStorage.setItem(
				KEY,
				JSON.stringify({ nodeId: this.nodeId, secretId: this.secretId, mode: this.mode })
			);
		} catch {
			/* ignore */
		}
	}
}

export const prefs = new Prefs();
