// Private connectors: renew the hub's 15 minute key lease from the vault's stored connector_dek, so an open vault keeps
// private connectors usable without a click. Loaded lazily by the vault store; every failure is non-fatal.
import { connectorsApi } from '$lib/api';
import { dekForHub, dekOf, findConnectorDek } from './connector';
import type { VaultItem } from './items';

/** Renew when fewer than this many seconds are left (the timer runs every 5 minutes, leases last 15). */
const RENEW_BELOW_S = 8 * 60;

/** Unlocks every private connector whose lease is missing or about to end and whose key is in the vault. Returns the ids renewed. */
export async function renewPrivateConnectors(items: VaultItem[], nowMs = Date.now()): Promise<string[]> {
	if (!items.some((i) => i.type === 'connector_dek')) return [];
	const { connectors } = await connectorsApi.list();
	const done: string[] = [];
	for (const c of connectors) {
		if (!c.private) continue;
		if ((c.unlocked_until ?? 0) - nowMs / 1000 > RENEW_BELOW_S) continue;
		const dek = dekOf(findConnectorDek(items, c.id));
		if (!dek) continue;
		try {
			await connectorsApi.unlock(c.id, dekForHub(dek));
			done.push(c.id);
		} catch {
			/* wrong key or connector gone: leave it locked, the connector modal explains */
		}
	}
	return done;
}
