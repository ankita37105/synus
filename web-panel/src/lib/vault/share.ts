// Sharing items with the user's servers: signed roster + per-node sealed item keys.
// Item keys are sealed ONLY to vault keys the user pinned (fingerprint compared) and that the hub still reports unchanged.
import { pvault, type PvGrant, type PvNodeKey } from '$lib/api/pvault';
import {
	buildRoster,
	parseRoster,
	sealIkForNode,
	signGrantSealedIk,
	signRoster,
	verifyRoster,
	vaultFingerprint,
	zero,
	type RosterNode
} from './crypto';
import { b64e } from './encoding';
import { itemIk, saveItem, scopeOf, type VaultItem } from './items';
import { getRing } from './session';
import { vaultPinState, type VaultPins, type VaultPinState } from './pins.svelte';

export interface NodeVaultInfo {
	nodeId: string;
	/** vault key the hub reports for this server (untrusted until pinned) */
	reportedPub: string;
	/** fingerprint computed locally from the reported key (never the hub's string) */
	fp: string;
	state: VaultPinState;
}

export async function describeNodeKeys(keys: PvNodeKey[], pins: VaultPins): Promise<NodeVaultInfo[]> {
	const out: NodeVaultInfo[] = [];
	for (const k of keys) {
		let fp = '';
		try {
			fp = await vaultFingerprint(k.vault_pub);
		} catch {
			continue; // malformed key: never offered for pinning
		}
		out.push({ nodeId: k.node_id, reportedPub: k.vault_pub, fp, state: vaultPinState(k.node_id, k.vault_pub, pins) });
	}
	return out;
}

/** Pinned nodes with their pinned key and locally computed fingerprint. */
export async function pinnedNodes(keys: PvNodeKey[], pins: VaultPins): Promise<RosterNode[]> {
	const out: RosterNode[] = [];
	for (const n of await describeNodeKeys(keys, pins)) if (n.state === 'pinned') out.push({ id: n.nodeId, fp: n.fp, pub_b64: n.reportedPub });
	return out;
}

const sameNodes = (a: RosterNode[], b: RosterNode[]) =>
	a.length === b.length && [...a].sort((x, y) => (x.id < y.id ? -1 : 1)).every((n, i) => n.id === [...b].sort((x, y) => (x.id < y.id ? -1 : 1))[i]!.id && n.pub_b64 === [...b].sort((x, y) => (x.id < y.id ? -1 : 1))[i]!.pub_b64);

/** Sign and PUT a new roster when the pinned node set (or inbox key) differs from the hub's. Returns true when updated. */
export async function syncRoster(nodes: RosterNode[], nowS = Math.floor(Date.now() / 1000)): Promise<boolean> {
	const { userId, keys } = getRing();
	const current = await pvault.roster();
	let lastTs = 0;
	if (current) {
		lastTs = current.ts ?? 0;
		try {
			// only trust a roster that verifies against OUR signing key; otherwise rebuild
			if (verifyRoster(current.roster, current.sig, b64e(keys.signPub))) {
				const r = parseRoster(current.roster);
				lastTs = Math.max(lastTs, r.ts);
				if (r.user_id === userId && r.inbox_pub === b64e(keys.inboxPub) && sameNodes(r.nodes, nodes)) return false;
			}
		} catch {
			/* rebuild below */
		}
	}
	const ts = Math.max(nowS, lastTs + 1); // strictly greater (anti-rollback)
	const canonical = buildRoster({ userId, ts, inboxPub: keys.inboxPub, nodes });
	await pvault.putRoster(canonical, signRoster(canonical, keys.signSecret));
	return true;
}

export interface ShareResult {
	rosterUpdated: boolean;
	granted: number;
	revoked: number;
	failed: number;
}

const desiredNodes = (item: VaultItem, pinned: RosterNode[]): RosterNode[] => {
	const s = scopeOf(item.payload as Record<string, unknown>);
	return s === 'all' ? pinned : pinned.filter((n) => s.includes(n.id));
};

/**
 * Make hub grants match each item's scope. Adding a server only seals the item key to it.
 * Removing a server rotates the item key (new IK, re-encrypt, re-grant the remaining servers),
 * because the removed server already knows the old key.
 */
export async function syncShares(items: VaultItem[], pinned: RosterNode[]): Promise<ShareResult> {
	const res: ShareResult = { rosterUpdated: false, granted: 0, revoked: 0, failed: 0 };
	res.rosterUpdated = await syncRoster(pinned);
	let grants: PvGrant[] = [];
	try {
		grants = await pvault.grants();
	} catch {
		return res;
	}
	const byItem = new Map<string, Set<string>>();
	const stale = new Map<string, Set<string>>(); // grants the node applied for an older version (or that failed)
	for (const g of grants) {
		if (!byItem.has(g.item_id)) byItem.set(g.item_id, new Set());
		byItem.get(g.item_id)!.add(g.node_id);
		const old = g.state === 'failed' || (g.applied_version ?? 0) > 0;
		if (old) {
			if (!stale.has(g.item_id)) stale.set(g.item_id, new Set());
			stale.get(g.item_id)!.add(g.node_id);
		}
	}
	const { userId, keys } = getRing();
	// A grant is signed for one item version + ciphertext + node: sealed key then signature (PVAULT-CRYPTO 5.1).
	const grantFor = (it: VaultItem, ik: Uint8Array, n: RosterNode) => {
		if (!it.ct) throw new Error('item ciphertext unavailable');
		return signGrantSealedIk(keys.signSecret, userId, it.id, it.type, it.version, n.id, it.ct, sealIkForNode(ik, n.pub_b64));
	};
	const batch: { item_id: string; node_id: string; sealed_ik: string; version: number }[] = [];
	const flush = async () => {
		while (batch.length) {
			const part = batch.splice(0, 50);
			try {
				const r = await pvault.putGrants(part);
				for (const x of r.results ?? []) if (x.state === 'failed') res.failed++;
				else res.granted++;
			} catch {
				res.failed += part.length;
			}
		}
	};
	for (const item of items) {
		const want = desiredNodes(item, pinned);
		const have = byItem.get(item.id) ?? new Set<string>();
		const wantIds = new Set(want.map((n) => n.id));
		const remove = [...have].filter((id) => !wantIds.has(id));
		let current = item;
		let ik: Uint8Array | null = null;
		try {
			if (remove.length) {
				for (const nodeId of remove) {
					try {
						await pvault.deleteGrant(item.id, nodeId);
						res.revoked++;
					} catch {
						res.failed++;
					}
				}
				// rotate: new key, re-encrypt, then every remaining server needs a fresh sealed key
				const saved = await saveItem({ existing: item, type: item.type, payload: item.payload as unknown as Record<string, unknown>, rotateKey: true });
				current = saved.item;
				ik = saved.ik;
				items[items.indexOf(item)] = current;
				for (const n of want) batch.push({ item_id: current.id, node_id: n.id, sealed_ik: grantFor(current, ik, n), version: current.version });
				continue;
			}
			// new servers, plus servers still holding an older version (an edit changes the ciphertext the signature covers)
			const add = want.filter((n) => !have.has(n.id) || stale.get(item.id)?.has(n.id));
			if (!add.length) continue;
			ik = itemIk(current);
			for (const n of add) batch.push({ item_id: current.id, node_id: n.id, sealed_ik: grantFor(current, ik, n), version: current.version });
		} catch {
			res.failed++;
		} finally {
			zero(ik);
		}
		if (batch.length >= 50) await flush();
	}
	await flush();
	return res;
}
