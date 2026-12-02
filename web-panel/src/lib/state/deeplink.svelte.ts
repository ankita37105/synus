// "Show me this message" requests. page.url.hash alone cannot express opening the same hit twice
// (the hash does not change), so each request bumps a nonce that bubbles react to.

/** how long a request stays valid for bubbles that mount a moment after it (cold navigation) */
export const DEEPLINK_TTL_MS = 3000;

class DeepLink {
	/** anchor id like "m-<message id>" */
	id = $state('');
	nonce = $state(0);
	at = 0;

	/** ask the bubble with this anchor to scroll into view and highlight */
	jump(anchor: string) {
		this.id = anchor;
		this.at = Date.now();
		this.nonce += 1;
	}
	/** true while a request is fresh (used by the chat to stop following the stream) */
	get fresh(): boolean {
		return !!this.id && Date.now() - this.at < DEEPLINK_TTL_MS;
	}
}

export const deepLink = new DeepLink();

/** "#m-<id>" in a URL hash: a message the page should land on */
export const isMessageHash = (hash: string): boolean => /^#m-.+/.test(hash);
