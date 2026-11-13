// Inline notices raised by non-component code (e.g. the hub says no server is available).
import type { NoServerReady } from '$lib/api/types';

/** The hub answered 409 no_server_ready: the chosen server cannot take the message right now. */
export interface NotReady extends NoServerReady {
	/** re-send the same message once in Synus cloud (never remembered on the chat); true when it was accepted */
	runInCloud: () => Promise<boolean>;
}

class Notices {
	noServer = $state(false);
	notReady = $state<NotReady | null>(null);
	clear() {
		this.noServer = false;
		this.notReady = null;
	}
}
export const notices = new Notices();
