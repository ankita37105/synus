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
	pin(nodeId: string, pubkey: string) {
		this.map = { ...this.map, [nodeId]: pubkey };
		this.save();
	}
	unpin(nodeId: string) {
		const { [nodeId]: _gone, ...rest } = this.map;
		this.map = rest;
		this.save();
	}
	stateOf(node: Pick<SynusNode, 'id' | 'pubkey'>): PinState {
		return pinState(node, this.map);
	}
}

export const pins = new PinStore();
pins.init();
