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
}

const hostOf = (origin: string) => {
	try {
		return new URL(origin).hostname;
	} catch {
		return origin;
	}
};

/** Turn one opened message into an item (or an update of an existing one). */
export async function applyMessage(m: InboxMessage, all: VaultItem[]): Promise<{ kind: 'logins' | 'sessions' | 'env'; item: VaultItem }> {
	const p = m.payload;
	if (m.type === 'save_login') {
		const origin = normOrigin(String(p.origin ?? ''));
		const username = String(p.username ?? '');
		const password = String(p.password ?? '');
		if (!password) throw new VaultError('bad_blob', 'Empty password.');
		const existing = all.find((i) => i.type === 'login' && (i.payload as LoginPayload).origins?.[0] === origin && (i.payload as LoginPayload).username === username);
		if (existing) {
			const next = { ...(existing.payload as LoginPayload), password };
			const { item } = await saveItem({ existing, type: 'login', payload: next });
			return { kind: 'logins', item };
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
			notes: `Saved by your server on ${new Date((m.ts || Date.now() / 1000) * 1000).toLocaleDateString()}`,
			scope: m.node_id ? [m.node_id] : 'all'
		};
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
		const { item } = await saveItem({ existing, type: 'session', payload });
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
			const r = await applyMessage(msg, all);
			const idx = all.findIndex((i) => i.id === r.item.id);
			if (idx >= 0) all[idx] = r.item;
			else all.push(r.item);
			out[r.kind]++;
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
	if (!parts.length) return null;
	return `${parts.join(' and ')} saved by your servers ${parts.length === 1 && s.logins + s.sessions + s.env === 1 ? 'was' : 'were'} added`;
}
