// Private connectors on top of the Private Vault (PVAULT-CRYPTO 4, `connector_dek`).
// Pure helpers only: the modal does the I/O through the vault store.
import { isConnectorDek } from './crypto';
import { uniqueLabel, type VaultItem } from './items';

/** The vault item that holds the DEK of one connector, or null. */
export function findConnectorDek(items: VaultItem[], connectorId: string): VaultItem | null {
	for (const i of items) {
		if (i.type !== 'connector_dek') continue;
		if ((i.payload as { connector_id?: unknown }).connector_id === connectorId) return i;
	}
	return null;
}

/** The base64 DEK stored in a connector_dek item, or null when the item is not usable. */
export function dekOf(item: VaultItem | null): string | null {
	const d = (item?.payload as { dek?: unknown } | undefined)?.dek;
	return isConnectorDek(d) ? d : null;
}

/**
 * Payload for a new connector_dek item. `scope` is left unset on purpose: the default ("all") shares the item with every
 * pinned server so an online server can lease the key to the hub for scheduled jobs (KEYD 7).
 */
export function connectorDekPayload(items: VaultItem[], connectorId: string, connectorLabel: string, dek: string): Record<string, unknown> {
	return { v: 1, label: uniqueLabel(items, `connector ${connectorLabel}`), connector_id: connectorId, dek };
}

/** Vault format (URL-safe, unpadded: what nodes require) from the standard padded base64 the hub endpoints use. */
export function dekForVault(std: string): string {
	return std.trim().replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

/** Standard base64 with padding, which is what the hub's private/unlock endpoints take. */
export function dekForHub(dek: string): string {
	let s = dek.replace(/-/g, '+').replace(/_/g, '/');
	while (s.length % 4) s += '=';
	return s;
}
