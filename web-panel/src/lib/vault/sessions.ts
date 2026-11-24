// Pure helpers for the Sessions tab: match the hub's session health rows (keyed by the public origin hash)
// to the user's own logins and saved sessions, group them by site, and word the results.
import type { PvSessionHealth, SessionStatus } from '$lib/api/pvault';
import { originHash } from './crypto';
import type { VaultItem } from './items';

const RANK: Record<SessionStatus, number> = { fresh: 0, expiring: 1, expired: 2 };

/** The worst status wins: expired > expiring > fresh. */
export function worstStatus(list: { status: SessionStatus }[]): SessionStatus {
	let w: SessionStatus = 'fresh';
	for (const s of list) if ((RANK[s.status] ?? 0) > RANK[w]) w = s.status;
	return w;
}

export const STATUS_LABEL: Record<SessionStatus, string> = { fresh: 'Fresh', expiring: 'Expiring soon', expired: 'Expired' };

export interface KnownSite {
	hash: string;
	/** the origin whose hash matched */
	origin: string;
	name: string;
	login: VaultItem | null;
	sessionItems: VaultItem[];
}

function safeHash(origin: string): string | null {
	try {
		return originHash(origin);
	} catch {
		return null;
	}
}

/** originHash(origin) -> the logins and saved sessions the user has for that origin (all origins of a login count). */
export function buildSiteIndex(items: VaultItem[]): Map<string, KnownSite> {
	const m = new Map<string, KnownSite>();
	const entry = (origin: string, name: string): KnownSite | null => {
		const hash = safeHash(origin);
		if (!hash) return null;
		let e = m.get(hash);
		if (!e) m.set(hash, (e = { hash, origin, name, login: null, sessionItems: [] }));
		return e;
	};
	for (const i of items) {
		const p = i.payload as Record<string, unknown>;
		if (i.type === 'login') {
			const origins = Array.isArray(p.origins) ? (p.origins as unknown[]).filter((o): o is string => typeof o === 'string') : [];
			for (const o of origins) {
				const e = entry(o, i.label);
				if (!e) continue;
				if (!e.login) {
					e.login = i;
					e.name = i.label;
					e.origin = o;
				}
			}
		} else if (i.type === 'session') {
			const o = String(p.origin ?? '');
			if (!o) continue;
			const e = entry(o, i.label);
			if (e) e.sessionItems.push(i);
		}
	}
	return m;
}

export interface SiteGroup {
	blind: string;
	known: boolean;
	name: string;
	origin: string | null;
	login: VaultItem | null;
	sessionItems: VaultItem[];
	servers: PvSessionHealth[];
	worst: SessionStatus;
	refreshing: boolean;
	/** a login with a password exists, so Synus can sign in again for the user */
	canRefresh: boolean;
}

export function groupSessions(health: PvSessionHealth[], items: VaultItem[]): SiteGroup[] {
	const index = buildSiteIndex(items);
	const by = new Map<string, PvSessionHealth[]>();
	for (const h of health) by.set(h.blind_site, [...(by.get(h.blind_site) ?? []), h]);
	const out: SiteGroup[] = [];
	for (const [blind, servers] of by) {
		const k = index.get(blind) ?? null;
		const sorted = [...servers].sort((a, b) => a.node_name.localeCompare(b.node_name));
		out.push({
			blind,
			known: !!k,
			name: k ? k.name : `Unknown site (saved on ${sorted[0]!.node_name})`,
			origin: k?.origin ?? null,
			login: k?.login ?? null,
			sessionItems: k?.sessionItems ?? [],
			servers: sorted,
			worst: worstStatus(sorted),
			refreshing: sorted.some((s) => s.refresh?.state === 'running'),
			canRefresh: !!k?.login && !!String((k.login.payload as Record<string, unknown>).password ?? '')
		});
	}
	return out.sort((a, b) => Number(b.known) - Number(a.known) || a.name.localeCompare(b.name));
}

/** "about 2 hours", "about 45 minutes", "a minute" */
export function retryText(seconds: number | undefined | null): string {
	const s = Number(seconds);
	if (!Number.isFinite(s) || s <= 0) return 'a little while';
	if (s < 90) return 'a minute';
	const mins = Math.round(s / 60);
	if (mins < 60) return `about ${mins} minutes`;
	const hours = Math.round(s / 3600);
	return hours === 1 ? 'about 1 hour' : `about ${hours} hours`;
}

/** Friendly text for a failed refresh request. */
export function refreshErrorText(e: { status?: number; code?: string; message?: string; data?: Record<string, unknown> }): string {
	const code = e.code ?? '';
	if (code === 'refresh_rate_limited' || e.status === 429) {
		const after = Number(e.data?.retry_after_s);
		return `We already tried recently. You can try again in ${retryText(after)}.`;
	}
	if (code === 'site_busy') return 'That site is being signed in to right now. Try again in a minute.';
	if (code === 'no_session_node') return 'None of your servers can sign in to this site yet. Use it once through one of your bots first.';
	if (code === 'node_offline') return 'The server that holds this session is offline. Bring it back online and try again.';
	return e.message || 'Could not start the refresh. Try again.';
}
