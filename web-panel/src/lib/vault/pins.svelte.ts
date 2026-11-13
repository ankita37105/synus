// Pinned VAULT public keys of servers (synus-vaultd), {node_id: vault_pub (B64 URL-safe)}. These are
// separate from the synus-link keys in lib/state/pins.svelte (PVAULT-CRYPTO exception 1). Public keys
// are not secret, so they live in localStorage. A key lands here only after the user compared the
// fingerprint with the one the server prints.
export const VAULT_PINS_KEY = 'synus.vaultpins.v1';
export type VaultPins = Record<string, string>;
export type VaultPinState = 'none' | 'unverified' | 'pinned' | 'mismatch';

function load(): VaultPins {
	try {
		const raw = JSON.parse(localStorage.getItem(VAULT_PINS_KEY) ?? '{}') as unknown;
		if (!raw || typeof raw !== 'object') return {};
		const out: VaultPins = {};
		for (const [k, v] of Object.entries(raw)) if (typeof v === 'string') out[k] = v;
		return out;
	} catch {
		return {};
	}
}

export function vaultPinState(nodeId: string, reportedPub: string | undefined, pins: VaultPins): VaultPinState {
	if (!reportedPub) return 'none';
	const p = pins[nodeId];
	if (!p) return 'unverified';
	return p === reportedPub ? 'pinned' : 'mismatch';
}

class VaultPinStore {
	map = $state<VaultPins>({});
	init() {
		this.map = load();
	}
	private save() {
		try {
			localStorage.setItem(VAULT_PINS_KEY, JSON.stringify(this.map));
		} catch {
			/* storage unavailable: pins last for this tab only */
		}
	}
	pin(nodeId: string, pub: string) {
		this.map = { ...load(), [nodeId]: pub };
		this.save();
	}
	unpin(nodeId: string) {
		const { [nodeId]: _gone, ...rest } = load();
		this.map = rest;
		this.save();
	}
}

export const vaultPins = new VaultPinStore();
vaultPins.init();
if (typeof window !== 'undefined') {
	window.addEventListener('storage', (e) => {
		if (e.key === VAULT_PINS_KEY || e.key === null) vaultPins.init();
	});
}
