// Item CRUD against the hub: everything is encrypted/decrypted here, the hub only sees ciphertext.
import { ApiError } from '$lib/api/client';
import { pvault, type PvItemWire } from '$lib/api/pvault';
import {
	blindSite,
	itemLabel,
	newIk,
	openPayload,
	sealPayload,
	unwrapIk,
	wrapIk,
	VaultError,
	zero,
	type ItemType,
	type Payload
} from './crypto';
import { newId } from './encoding';
import { getRing } from './session';

export interface VaultItem<P extends Record<string, unknown> = Payload> {
	id: string;
	type: ItemType;
	version: number;
	payload: P;
	wrapped_ik: string;
	/** ciphertext of this version (grants sign over its hash) */
	ct?: string;
	label: string;
	created_at: number;
	updated_at: number;
}
export interface BrokenItem {
	id: string;
	type: ItemType;
	version: number;
	error: string;
}

export class ConflictError extends Error {
	constructor() {
		super('This item was changed somewhere else. It has been reloaded; try again.');
		this.name = 'ConflictError';
	}
}

export function decryptItem(w: PvItemWire, userId: string, uvk: Uint8Array): VaultItem {
	const ik = unwrapIk(uvk, userId, w.id, w.type, w.wrapped_ik);
	try {
		const payload = openPayload(ik, userId, w.id, w.type, w.version, w.ct) as unknown as Payload;
		return {
			id: w.id,
			type: w.type,
			version: w.version,
			payload,
			wrapped_ik: w.wrapped_ik,
			ct: w.ct,
			label: itemLabel(w.type, payload),
			created_at: w.created_at ?? 0,
			updated_at: w.updated_at ?? 0
		};
	} finally {
		zero(ik);
	}
}

export async function loadItems(): Promise<{ items: VaultItem[]; broken: BrokenItem[] }> {
	const { userId, uvk } = getRing();
	const wire = await pvault.items();
	const items: VaultItem[] = [];
	const broken: BrokenItem[] = [];
	for (const w of wire) {
		if (w.deleted) continue;
		try {
			items.push(decryptItem(w, userId, uvk));
		} catch (e) {
			broken.push({ id: w.id, type: w.type, version: w.version, error: e instanceof Error ? e.message : 'Could not decrypt' });
		}
	}
	return { items, broken };
}

/** Labels are unique per user, case-insensitively, and are how agents refer to items. */
export function labelTaken(items: VaultItem[], label: string, exceptId?: string): boolean {
	const l = label.trim().toLowerCase();
	return items.some((i) => i.id !== exceptId && i.label.trim().toLowerCase() === l && i.type !== 'session');
}

/** First free label: "Shop", then "Shop (2)", ... */
export function uniqueLabel(items: VaultItem[], base: string): string {
	let b = base.replace(/[^A-Za-z0-9._ -]/g, '').trim().slice(0, 56) || 'Item';
	if (!labelTaken(items, b)) return b;
	for (let n = 2; n < 1000; n++) {
		const c = `${b} (${n})`;
		if (!labelTaken(items, c)) return c;
	}
	return `${b} ${Date.now()}`;
}

function sitesFor(type: ItemType, payload: Record<string, unknown>, bk: Uint8Array): { blind_site?: string; sites?: string[] } {
	let origins: string[] = [];
	if (type === 'login') origins = (payload.origins as string[]) ?? [];
	else if (type === 'session') origins = [String(payload.origin ?? '')];
	origins = origins.filter(Boolean);
	if (!origins.length) return {};
	const all = origins.map((o) => blindSite(bk, o));
	return { blind_site: all[0]!, ...(all.length > 1 ? { sites: all.slice(1) } : {}) };
}

export interface SaveOpts {
	existing?: VaultItem | null;
	type: ItemType;
	payload: Record<string, unknown>;
	/** new item key (needed when a server lost access: the old key may be known to it) */
	rotateKey?: boolean;
	/** other items, for label uniqueness */
	all?: VaultItem[];
}

/** Create (version 0) or update (version N). The payload is sealed with AAD version N+1, the version the hub stores. */
export async function saveItem(o: SaveOpts): Promise<{ item: VaultItem; ik: Uint8Array }> {
	const { userId, uvk, keys } = getRing();
	const payload = { ...o.payload, v: 1 as const };
	const label = itemLabel(o.type, payload);
	if (o.all && o.type !== 'note' && o.type !== 'session' && labelTaken(o.all, label, o.existing?.id))
		throw new VaultError('label_taken', `You already have an item called “${label}”.`);
	const id = o.existing?.id ?? newId();
	const seen = o.existing?.version ?? 0;
	const next = seen + 1;
	let ik: Uint8Array;
	let wrapped: string;
	if (o.existing && !o.rotateKey) {
		wrapped = o.existing.wrapped_ik;
		ik = unwrapIk(uvk, userId, id, o.type, wrapped);
	} else {
		ik = newIk();
		wrapped = wrapIk(uvk, userId, id, o.type, ik);
	}
	const ct = sealPayload(ik, userId, id, o.type, next, payload);
	try {
		const w = await pvault.putItem(id, { type: o.type, version: seen, ct, wrapped_ik: wrapped, ...sitesFor(o.type, payload, keys.blind) });
		const stored = w.version ?? next;
		// spec: stored version is N+1; the payload AAD binds that version, so anything else is unusable
		if (stored !== next) throw new VaultError('version_mismatch', 'The server stored an unexpected version. Reload and try again.');
		const item: VaultItem = {
			id,
			type: o.type,
			version: stored,
			payload: payload as unknown as Payload,
			wrapped_ik: wrapped,
			ct,
			label,
			created_at: w.created_at ?? o.existing?.created_at ?? Math.floor(Date.now() / 1000),
			updated_at: w.updated_at ?? Math.floor(Date.now() / 1000)
		};
		return { item, ik };
	} catch (e) {
		zero(ik);
		if (e instanceof ApiError && e.status === 409 && e.code === 'version_conflict') throw new ConflictError();
		throw e;
	}
}

export async function removeItem(item: { id: string; version: number }): Promise<void> {
	try {
		await pvault.deleteItem(item.id, item.version);
	} catch (e) {
		if (e instanceof ApiError && e.status === 409 && e.code === 'version_conflict') throw new ConflictError();
		throw e;
	}
}

export function itemIk(item: VaultItem): Uint8Array {
	const { userId, uvk } = getRing();
	return unwrapIk(uvk, userId, item.id, item.type, item.wrapped_ik);
}

/** The scope a payload asks for. Default: every server. */
export function scopeOf(p: Record<string, unknown>): 'all' | string[] {
	const s = p.scope;
	if (Array.isArray(s)) return s.filter((x): x is string => typeof x === 'string');
	return 'all';
}
