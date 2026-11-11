// Pinned node public keys: {node_id: pubkey}. Public keys are not secret, so they live in
// localStorage. A key lands here only after the user confirmed its fingerprint.
import { pinState, type PinState, type Pins } from '$lib/crypto/seal';
import type { SynusNode } from '$lib/api/types';

export const PINS_KEY = 'synus.pins.v1';

function load(): Pins {
	try {
		const raw = JSON.parse(localStorage.getItem(PINS_KEY) ?? '{}') as unknown;
		if (!raw || typeof raw !== 'object') return {};
		const out: Pins = {};
		for (const [k, v] of Object.entries(raw)) if (typeof v === 'string') out[k] = v;
		return out;
	} catch {
		return {};
	}
}

class PinStore {
	map = $state<Pins>({});

	/** (Re)read from localStorage. */
	init() {
		this.map = load();
	}
	private save() {
		try {
			localStorage.setItem(PINS_KEY, JSON.stringify(this.map));
		} catch {
			/* storage unavailable: pins last for this tab only */
		}
	}
	/**
	 * Read-modify-write against what is stored right now, never against this tab's possibly stale
	 * copy, so a pin another tab revoked cannot come back (and one it added is not lost).
	 */
	pin(nodeId: string, pubkey: string) {
		this.map = { ...load(), [nodeId]: pubkey };
		this.save();
	}
	unpin(nodeId: string) {
		const { [nodeId]: _gone, ...rest } = load();
		this.map = rest;
		this.save();
	}
	stateOf(node: Pick<SynusNode, 'id' | 'pubkey'>): PinState {
		return pinState(node, this.map);
	}
}

export const pins = new PinStore();
pins.init();

// Another tab changed the pins: follow it (a null key means storage was cleared).
if (typeof window !== 'undefined') {
	window.addEventListener('storage', (e) => {
		if (e.key === PINS_KEY || e.key === null) pins.init();
	});
}
