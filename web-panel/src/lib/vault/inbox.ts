// Inbox (PVAULT-CRYPTO 7): things servers saved for the user (logins, sessions, env vars) arrive sealed
// to the inbox key. On unlock we open them, turn them into real items and delete the inbox row.
import { pvault } from '$lib/api/pvault';
import { openInbox, VaultError, type InboxMessage, type LoginPayload, type SessionPayload, type EnvPayload } from './crypto';
import { normOrigin } from './encoding';
import { saveItem, uniqueLabel, type VaultItem } from './items';
import { getRing } from './session';

export interface InboxSummary {
	logins: number;
	sessions: number;
	env: number;
	skipped: number;
	items: VaultItem[];
	/** changes to an existing login/session that wait for the user's confirmation (never applied silently) */
	review?: number;
}

/** Marker on a pending item: it proposes to replace item `replaces`. Pending items are never shared with servers (scope []). */
export interface PendingReview {
	replaces: string;
	node_id?: string;
	ts: number;
}
export const pendingOf = (i: VaultItem): PendingReview | null => {
	const p = (i.payload as Record<string, unknown>).pending_review as PendingReview | undefined;
	return p && typeof p === 'object' && typeof p.replaces === 'string' ? p : null;
};
export const isPendingReview = (i: VaultItem) => pendingOf(i) !== null;

const MAX_PREVIOUS = 3;

/** What accepting a pending login/session would change, for the confirm dialog. Secrets are not included, only whether they differ. */
export function reviewDiff(target: VaultItem, pending: VaultItem): { field: string; from: string; to: string }[] {
	const a = target.payload as Record<string, unknown>;
	const b = pending.payload as Record<string, unknown>;
	if (target.type === 'login') {
		return [{ field: 'Password', from: 'saved password', to: a.password === b.password ? 'same password' : 'new password from your server' }];
	}
	const cookies = (p: Record<string, unknown>) => ((p.storage_state as { cookies?: unknown[] } | undefined)?.cookies ?? []).length;
	return [
		{ field: 'Saved session', from: `${cookies(a)} cookies`, to: `${cookies(b)} cookies, captured ${new Date(Number(b.captured_at ?? 0) * 1000).toLocaleString()}` }
	];
}

/** The payload to save over the target when the user accepts. The old password stays recoverable in previous_passwords (newest first). */
export function acceptedPayload(target: VaultItem, pending: VaultItem): Record<string, unknown> {
	const a = { ...(target.payload as Record<string, unknown>) };
	const b = pending.payload as Record<string, unknown>;
	if (target.type === 'login') {
		const prev = Array.isArray(a.previous_passwords) ? (a.previous_passwords as unknown[]) : [];
		a.previous_passwords = [{ password: a.password, replaced_at: Math.floor(Date.now() / 1000) }, ...prev].slice(0, MAX_PREVIOUS);
		a.password = b.password;
		return a;
	}
	// sessions are short-lived cookies: the new capture replaces the old one
	a.storage_state = b.storage_state;
	a.captured_at = b.captured_at;
	if (b.node_id) a.node_id = b.node_id;
	return a;
}

const hostOf = (origin: string) => {
	try {
		return new URL(origin).hostname;
	} catch {
		return origin;
	}
};

/** Turn one opened message into an item (or an update of an existing one). */
/** At most this many brand-new agent logins are shared with every server automatically per inbox run; the rest wait, unshared, for review. */
export const MAX_AGENT_LOGINS_PER_RUN = 20;

export async function applyMessage(m: InboxMessage, all: VaultItem[], budget?: { agentLogins: number }): Promise<{ kind: 'logins' | 'sessions' | 'env' | 'review' | 'same'; item: VaultItem }> {
	const p = m.payload;
	if (m.type === 'save_login') {
		const origin = normOrigin(String(p.origin ?? ''));
		const username = String(p.username ?? '');
		const password = String(p.password ?? '');
		if (!password) throw new VaultError('bad_blob', 'Empty password.');
		const signupId = typeof p.signup_id === 'string' && p.signup_id ? p.signup_id : '';
		const signupRev = Number.isSafeInteger(p.signup_rev) && Number(p.signup_rev) > 0 ? Number(p.signup_rev) : 0;
		const notes = typeof p.notes === 'string' ? p.notes.trim().slice(0, 500) : '';
		const existing = all.find((i) => i.type === 'login' && (i.payload as LoginPayload).origins?.[0] === origin && (i.payload as LoginPayload).username === username);
		if (existing) {
			const ex = existing.payload as LoginPayload;
			if (ex.password === password) return { kind: 'same', item: existing };
			// The same agent signup re-saving its own account (e.g. after a password reset) updates it in place.
			// Only from the server that created it: the signup id is a server-made secret the hub never sees.
			if (signupId && ex.source === 'agent' && ex.signup_id === signupId && !!m.node_id && ex.source_node === m.node_id) {
				// Inbox rows can arrive out of order: never let an older revision of this signup win.
				if (signupRev <= Number(ex.signup_rev ?? 0)) return { kind: 'same', item: existing };
				const prev = Array.isArray(ex.previous_passwords) ? ex.previous_passwords : [];
				const updated: LoginPayload = {
					...ex,
					password,
					signup_rev: signupRev,
					previous_passwords: [{ password: ex.password, replaced_at: Math.floor(Date.now() / 1000) }, ...prev].slice(0, MAX_PREVIOUS),
					...(notes ? { notes } : {})
				};
				const { item } = await saveItem({ existing, type: 'login', payload: updated });
				return { kind: 'logins', item };
			}
			// Anything else: a server (or a compromised hub pretending to be one) must never silently replace a saved password.
			const prior = all.find((i) => pendingOf(i)?.replaces === existing.id);
			const payload: LoginPayload = {
				v: 1,
				label: prior ? (prior.payload as LoginPayload).label : uniqueLabel(all, `${existing.label} pending review`),
				url: origin,
				origins: [origin],
				username,
				password,
				allowed_hosts: [hostOf(origin)],
				notes: `Proposed by your server on ${new Date((m.ts || Date.now() / 1000) * 1000).toLocaleDateString()}. Review it before it replaces ${existing.label}.`,
				scope: [],
				pending_review: { replaces: existing.id, ...(m.node_id ? { node_id: m.node_id } : {}), ts: Number(m.ts || Math.floor(Date.now() / 1000)) } satisfies PendingReview
			};
			const { item } = await saveItem({ existing: prior ?? null, type: 'login', payload });
			return { kind: 'review', item };
		}
		const label = uniqueLabel(all, typeof p.label === 'string' && p.label ? p.label : hostOf(origin));
		const payload: LoginPayload = {
			v: 1,
			label,
			url: origin,
			origins: [origin],
			username,
			password,
			allowed_hosts: [hostOf(origin)],
			notes: notes || `Saved by your server on ${new Date((m.ts || Date.now() / 1000) * 1000).toLocaleDateString()}`,
			...(signupId ? { signup_id: signupId, signup_rev: signupRev } : {}),
			created_at: Math.floor(Number(m.ts) || Date.now() / 1000),
			// Marks an account the agent created, so the user can review or revoke it (shown as "Added by the agent").
			source: 'agent',
			...(m.node_id ? { source_node: m.node_id } : {}),
			// A brand-new account (no item with this website + username) works on every server (VAULT-LOGIN-REQUEST 2),
			// but only up to a cap per run: beyond it the login is kept unshared until the user reviews it.
			scope: !budget || budget.agentLogins < MAX_AGENT_LOGINS_PER_RUN ? 'all' : []
		};
		if (budget) budget.agentLogins++;
		const { item } = await saveItem({ type: 'login', payload, all });
		return { kind: 'logins', item };
	}
	if (m.type === 'session') {
		const origin = normOrigin(String(p.origin ?? ''));
		const storage = p.storage_state as SessionPayload['storage_state'] | undefined;
		if (!storage || typeof storage !== 'object') throw new VaultError('bad_blob', 'Empty session.');
		const existing = all.find((i) => i.type === 'session' && (i.payload as SessionPayload).origin === origin);
		const payload: SessionPayload = {
			v: 1,
			label: `${hostOf(origin)} session`,
			origin,
			storage_state: storage,
			captured_at: Number(p.captured_at ?? m.ts ?? Math.floor(Date.now() / 1000)),
			...(m.node_id ? { node_id: m.node_id } : {}),
			scope: existing ? ((existing.payload as SessionPayload).scope ?? 'all') : 'all'
		};
		if (existing) {
			// never overwrite a saved session silently: park the new capture for review (not shared with servers)
			const prior = all.find((i) => pendingOf(i)?.replaces === existing.id);
			const pend = {
				...payload,
				label: `${hostOf(origin)} session pending review`,
				scope: [] as string[],
				pending_review: { replaces: existing.id, ...(m.node_id ? { node_id: m.node_id } : {}), ts: Number(m.ts || Math.floor(Date.now() / 1000)) } satisfies PendingReview
			};
			const { item } = await saveItem({ existing: prior ?? null, type: 'session', payload: pend });
			return { kind: 'review', item };
		}
		const { item } = await saveItem({ type: 'session', payload });
		return { kind: 'sessions', item };
	}
	if (m.type === 'env') {
		const name = String(p.name ?? '');
		const value = String(p.value ?? '');
		const label = uniqueLabel(all, name);
		const payload: EnvPayload = { v: 1, label, name, value, allowed_hosts: [], notes: '', scope: m.node_id ? [m.node_id] : 'all' };
		const { item } = await saveItem({ type: 'env', payload, all });
		return { kind: 'env', item };
	}
	throw new VaultError('unknown_type', `Unknown inbox message type “${m.type}”.`);
}

/** Process every inbox row. Rows that cannot be read or are malformed are dropped; failures to save leave the row for next time. */
export async function processInbox(current: VaultItem[]): Promise<InboxSummary> {
	const { keys } = getRing();
	const rows = await pvault.inbox();
	const out: InboxSummary = { logins: 0, sessions: 0, env: 0, skipped: 0, items: [] };
	const all = [...current];
	const budget = { agentLogins: 0 };
	for (const row of rows) {
		let msg: InboxMessage;
		try {
			msg = openInbox(keys.inboxPub, keys.inboxSecret, row.sealed);
		} catch {
			out.skipped++;
			await pvault.deleteInbox(row.id).catch(() => {});
			continue;
		}
		try {
			const r = await applyMessage(msg, all, budget);
			const idx = all.findIndex((i) => i.id === r.item.id);
			if (idx >= 0) all[idx] = r.item;
			else all.push(r.item);
			if (r.kind === 'review') out.review = (out.review ?? 0) + 1;
			else if (r.kind !== 'same') out[r.kind]++;
			out.items.push(r.item);
		} catch (e) {
			if (e instanceof VaultError && (e.code === 'bad_origin' || e.code === 'bad_blob' || e.code === 'unknown_type' || e.code === 'bad_name' || e.code === 'bad_label')) {
				out.skipped++;
				await pvault.deleteInbox(row.id).catch(() => {});
			}
			continue; // network/conflict problems: keep the row, try again at next unlock
		}
		await pvault.deleteInbox(row.id).catch(() => {});
	}
	return out;
}

export function inboxToast(s: InboxSummary): string | null {
	const parts: string[] = [];
	if (s.logins) parts.push(`${s.logins} login${s.logins === 1 ? '' : 's'}`);
	if (s.sessions) parts.push(`${s.sessions} session${s.sessions === 1 ? '' : 's'}`);
	if (s.env) parts.push(`${s.env} key${s.env === 1 ? '' : 's'}`);
	const added = parts.length ? `${parts.join(' and ')} saved by your servers ${parts.length === 1 && s.logins + s.sessions + s.env === 1 ? 'was' : 'were'} added` : null;
	const review = s.review ? `${s.review} change${s.review === 1 ? '' : 's'} from your servers ${s.review === 1 ? 'needs' : 'need'} your review` : null;
	return [added, review].filter(Boolean).join('. ') || null;
}
