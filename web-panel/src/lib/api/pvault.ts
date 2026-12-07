// REST client for the Private Vault and account security endpoints (docs/specs/PVAULT-API.md).
// Reuses the shared request helper. A valid login session opens the vault: the hub no longer answers
// 423 vault_locked or 403 vault_closed, so there are no lock/reopen hooks any more.
import { ApiError, request, type RequestOpts } from './client';

export interface PvState {
	initialized: boolean;
	lock_state: 'ok' | 'reverify';
	strict: boolean;
	open_until: number | null;
	enroll_until: number | null;
	sign_pub: string | null;
	inbox_pub: string | null;
	devices: number;
	keywraps: number;
	has_email: boolean;
	has_2fa: boolean;
	mailer: boolean;
	recovery_pending: boolean;
	/** always 0: there is no idle lock */
	idle_lock_s: number;
	/** the hub holds this account's vault key sealed under its master key: any signed-in browser opens by itself */
	has_hub_wrap?: boolean;
	/** false when the hub has no master key; the browser then keeps the per-browser unlock flow */
	hub_wrap_available?: boolean;
}

export interface PvKeywrap {
	id: string;
	kind: 'passphrase' | 'passkey' | 'recovery' | 'node';
	label?: string;
	params: Record<string, unknown>;
	wrapped_uvk: string;
	created_at?: number;
}
export interface PvItemWire {
	id: string;
	type: 'env' | 'login' | 'note' | 'session' | 'connector_dek';
	version: number;
	ct: string;
	wrapped_ik: string;
	size?: number;
	blind_site?: string | null;
	sites?: string[];
	created_at?: number;
	updated_at?: number;
	deleted?: boolean;
}
export interface PvDevice {
	id: string;
	name: string;
	created_at: number;
	last_used_at?: number | null;
	revoked_at?: number | null;
}
export interface PvNodeKey {
	node_id: string;
	vault_pub: string;
	fp: string;
	updated_at?: number;
}
export interface PvGrant {
	item_id: string;
	node_id: string;
	state: 'queued' | 'applied' | 'failed';
	applied_version?: number;
	error?: string;
	updated_at?: number;
}
export interface PvInboxRow {
	id: string;
	node_id: string;
	sealed: string;
	created_at?: number;
}
export interface PvRosterWire {
	roster: string;
	sig: string;
	sign_pub: string;
	ts: number;
}
export interface AccountSecurity {
	email: { address: string; verified: boolean };
	totp: boolean;
	backup_codes_left: number;
	passkeys: number;
	mailer: boolean;
}
export interface AccountPasskey {
	id: string;
	name: string;
	prf: boolean;
	created_at?: number;
	last_used_at?: number | null;
}

export type SessionStatus = 'fresh' | 'expiring' | 'expired';
export interface PvSessionRefresh {
	state: 'none' | 'running' | 'ok' | 'failed';
	at?: number;
	error?: string;
}
export interface PvSessionHealth {
	/** node origin hash: base64url(SHA-256("pv1|site|" + origin)), not the item blind_site */
	blind_site: string;
	node_id: string;
	node_name: string;
	status: SessionStatus;
	captured_at: number;
	refresh: PvSessionRefresh;
}
export interface PvSite {
	blind_site: string;
	single_session: boolean;
	owner_node: string;
}
export interface PvRecoveryStatus {
	recovery_id?: string;
	status: 'none' | 'pending' | 'ready' | 'failed' | 'cancelled' | string;
	ready_at?: number;
	attempts_left?: number;
	sealed_uvk?: string;
}

const pv = <T>(path: string, opts: RequestOpts = {}): Promise<T> => request<T>(path, opts);
const q = (o: Record<string, string | number | undefined>) => {
	const p = new URLSearchParams();
	for (const [k, v] of Object.entries(o)) if (v !== undefined && v !== '') p.set(k, String(v));
	const s = p.toString();
	return s ? `?${s}` : '';
};

export const pvault = {
	// state + setup
	state: () => pv<PvState>('/api/pvault/state'),
	setup: (body: unknown) => pv<{ device_id: string; keywrap_id: string }>('/api/pvault/setup', { method: 'POST', body }),
	setStrict: (strict: boolean) => pv<PvState>('/api/pvault/state', { method: 'PUT', body: { strict } }),
	/** delete this account's whole vault (items, wraps, devices) so a fresh one can be created; confirm must be true */
	reset: () => pv<{ ok: boolean; items_deleted: number }>('/api/pvault/reset', { method: 'POST', body: { confirm: true } }),
	/** the vault key, unsealed by the hub for this signed-in session (404 no_hub_wrap, 503 hub_wrap_unavailable) */
	hubWrap: () => pv<{ uvk: string }>('/api/pvault/hub-wrap'),
	/** hand the hub the vault key (URL-safe base64) so it can open the vault for every signed-in browser */
	putHubWrap: (uvk: string) => pv<{ ok: boolean }>('/api/pvault/hub-wrap', { method: 'PUT', body: { uvk } }),

	// key wraps
	keywraps: () => pv<{ keywraps: PvKeywrap[] }>('/api/pvault/keywraps').then((r) => r.keywraps ?? []),
	addKeywrap: (body: unknown) => pv<PvKeywrap>('/api/pvault/keywraps', { method: 'POST', body }),
	deleteKeywrap: (id: string) => pv<void>(`/api/pvault/keywraps/${encodeURIComponent(id)}`, { method: 'DELETE' }),

	// items
	items: (type?: string, since?: number) => pv<{ items: PvItemWire[] }>(`/api/pvault/items${q({ type, since })}`).then((r) => r.items ?? []),
	putItem: (id: string, body: unknown) => pv<PvItemWire>(`/api/pvault/items/${encodeURIComponent(id)}`, { method: 'PUT', body }),
	deleteItem: (id: string, version: number) => pv<void>(`/api/pvault/items/${encodeURIComponent(id)}?version=${version}`, { method: 'DELETE' }),

	// devices + handshake
	devices: () => pv<{ devices: PvDevice[]; current_device_id?: string }>('/api/pvault/devices'),
	addDevice: (body: { id: string; name: string; pub_spki: string }) => pv<PvDevice>('/api/pvault/devices', { method: 'POST', body }),
	revokeDevice: (id: string) => pv<void>(`/api/pvault/devices/${encodeURIComponent(id)}`, { method: 'DELETE' }),
	handshakeBegin: (device_id: string) =>
		request<{ handshake_id: string; challenge: string; expires_at: number; strict: boolean; passkey_request: unknown | null }>('/api/pvault/handshake/begin', {
			method: 'POST',
			body: { device_id }
		}),
	handshakeComplete: (body: unknown) =>
		request<{ open_until: number; lock_state: string; device_id: string }>('/api/pvault/handshake/complete', { method: 'POST', body }),

	// re-verification / enrolment
	reverifySend: (purpose: 'reverify' | 'enroll', method: 'email' | 'totp' | 'stepup') =>
		request<{ sent?: boolean; expires_in?: number; nonce?: string }>('/api/pvault/reverify/send', { method: 'POST', body: { purpose, method } }),
	reverifyVerify: (body: { purpose: 'reverify' | 'enroll'; email_code?: string; totp_code?: string; backup_code?: string; stepup_sig?: string }) =>
		request<{ ok: boolean; lock_state: string; enroll_until?: number }>('/api/pvault/reverify/verify', { method: 'POST', body }),

	// server recovery (phase 7)
	recoveryStatus: () => request<PvRecoveryStatus>('/api/pvault/recovery/status'),
	/** With the emailed link's token this works without a login session; with a session the token may be omitted. */
	recoveryCancel: (recovery_id: string, token?: string) =>
		request<{ status: string }>('/api/pvault/recovery/cancel', { method: 'POST', body: token ? { recovery_id, token } : { recovery_id } }),

	// saved sessions: health per server, refresh, forget, one-device-at-a-time sites
	listSessions: () => request<{ sessions: PvSessionHealth[] }>('/api/pvault/sessions').then((r) => r.sessions ?? []),
	refreshSession: (body: { blind_site: string; origin: string; label: string; node_id?: string }) =>
		pv<{ task_id: string; node_id: string; node_name: string }>('/api/pvault/sessions/refresh', { method: 'POST', body }),
	forgetSession: (blindSite: string) => pv<void>(`/api/pvault/sessions/${encodeURIComponent(blindSite)}`, { method: 'DELETE' }),
	listSites: () => request<{ sites: PvSite[] }>('/api/pvault/sites').then((r) => r.sites ?? []),
	putSite: (blindSite: string, body: { single_session: boolean; owner_node: string }) =>
		pv<PvSite>(`/api/pvault/sites/${encodeURIComponent(blindSite)}`, { method: 'PUT', body }),

	// NOT in PVAULT-API.md: delivering the recovery PIN (sealed to the node vault key) has no endpoint yet; the call is
	// isolated here so it can be pointed at the real route (callers treat 404/405 as "not available on this hub").
	recoveryPin: (node_id: string, frame: { sealed_request: string; recovery_id: string; ts: number; sig: string }) =>
		request<void>('/api/pvault/recovery/pin', { method: 'POST', body: { node_id, ...frame } }),

	/** Confirm a server's pending vault signing key with a browser signature (PVAULT-NODE 6.1). */
	trustNode: (node_id: string, ts: number, sig: string) => request<{ ok: boolean }>('/api/pvault/trust', { method: 'POST', body: { node_id, ts, sig } }),

	// node grants, roster, inbox
	putGrants: (grants: { item_id: string; node_id: string; sealed_ik: string; version: number }[]) =>
		pv<{ results: { item_id: string; node_id: string; state: string; error?: string }[] }>('/api/pvault/node-grants', { method: 'PUT', body: { grants } }),
	grants: () => pv<{ grants: PvGrant[] }>('/api/pvault/node-grants').then((r) => r.grants ?? []),
	deleteGrant: (itemId: string, nodeId: string) =>
		pv<void>(`/api/pvault/node-grants/${encodeURIComponent(itemId)}/${encodeURIComponent(nodeId)}`, { method: 'DELETE' }),
	nodeKeys: () => pv<{ keys: PvNodeKey[] }>('/api/pvault/node-keys').then((r) => r.keys ?? []),
	putRoster: (roster: string, sig: string) => pv<{ ts: number }>('/api/pvault/roster', { method: 'PUT', body: { roster, sig } }),
	roster: async (): Promise<PvRosterWire | null> => {
		try {
			return await pv<PvRosterWire>('/api/pvault/roster');
		} catch (e) {
			if (e instanceof ApiError && e.status === 404) return null;
			throw e;
		}
	},
	inbox: () => pv<{ items: PvInboxRow[] }>('/api/pvault/inbox').then((r) => r.items ?? []),
	deleteInbox: (id: string) => pv<void>(`/api/pvault/inbox/${encodeURIComponent(id)}`, { method: 'DELETE' })
};

// ---------- account security ----------
export const accountSecurity = {
	get: () => request<AccountSecurity>('/api/account/security'),
	emailSet: (email: string, password: string) => request<{ sent: boolean; expires_in: number }>('/api/account/email/set', { method: 'POST', body: { email, password } }),
	emailVerify: (code: string) => request<{ email: string; verified: boolean }>('/api/account/email/verify', { method: 'POST', body: { code } }),
	totpBegin: (password: string) => request<{ secret: string; otpauth_uri: string }>('/api/account/2fa/totp/begin', { method: 'POST', body: { password } }),
	totpConfirm: (code: string) => request<{ backup_codes: string[] }>('/api/account/2fa/totp/confirm', { method: 'POST', body: { code } }),
	totpDisable: (body: { code?: string; backup_code?: string; password: string }) => request<void>('/api/account/2fa/totp/disable', { method: 'POST', body }),
	backupCodesRegenerate: (code: string) => request<{ backup_codes: string[] }>('/api/account/2fa/backup-codes', { method: 'POST', body: { code } }),
	backupCodesRemaining: () => request<{ remaining: number }>('/api/account/2fa/backup-codes'),
	passkeyBegin: (name: string, password: string) => request<{ options: unknown }>('/api/account/passkeys/register/begin', { method: 'POST', body: { name, password } }),
	passkeyComplete: (body: { name: string; credential: unknown; prf_enabled: boolean }) =>
		request<{ id: string; name: string; prf: boolean }>('/api/account/passkeys/register/complete', { method: 'POST', body }),
	passkeys: () => request<{ passkeys: AccountPasskey[] }>('/api/account/passkeys').then((r) => r.passkeys ?? []),
	deletePasskey: (id: string, password: string) => request<void>(`/api/account/passkeys/${encodeURIComponent(id)}`, { method: 'DELETE', body: { password } })
};
