// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { loadSodium, sodiumNow } from '$lib/vault/sodium';
import { b64d, b64e, utf8 } from '$lib/vault/encoding';
import { deriveKeys, grantMessage, newUvk, openPayload, parseRoster, sealInboxMessage, unwrapIk, verifyRoster, vaultFingerprint, type LoginPayload } from '$lib/vault/crypto';
import { clearRing, setRing } from '$lib/vault/session';

await loadSodium();

vi.mock('$lib/api/client', () => ({ ApiError: class extends Error { status: number; code: string; constructor(s = 0, c = '', m = '') { super(m); this.status = s; this.code = c; } }, request: vi.fn() }));

// ---------- in-memory hub ----------
const hub = vi.hoisted(() => ({
	items: new Map<string, Record<string, unknown>>(),
	grants: [] as { item_id: string; node_id: string; sealed_ik: string; version: number }[],
	inbox: [] as { id: string; node_id: string; sealed: string }[],
	roster: null as null | { roster: string; sig: string; sign_pub: string; ts: number },
	deleted: [] as string[]
}));

vi.mock('$lib/api/pvault', async () => {
	const { ApiError: ApiErrorMock } = await import('$lib/api/client');
	class Conflict extends ApiErrorMock {
		constructor() {
			super(409, 'version_conflict', 'conflict');
		}
	}
	return {
		pvault: {
			items: async () => [...hub.items.values()],
			putItem: async (id: string, body: { type: string; version: number; ct: string; wrapped_ik: string; blind_site?: string; sites?: string[] }) => {
				const cur = hub.items.get(id) as { version: number } | undefined;
				if ((cur?.version ?? 0) !== body.version) throw new Conflict();
				const stored = { id, type: body.type, version: body.version + 1, ct: body.ct, wrapped_ik: body.wrapped_ik, blind_site: body.blind_site ?? null, sites: body.sites ?? [], created_at: 1, updated_at: 2 };
				hub.items.set(id, stored);
				return stored;
			},
			deleteItem: async (id: string, version: number) => {
				const cur = hub.items.get(id) as { version: number } | undefined;
				if (!cur || cur.version !== version) throw new Conflict();
				hub.items.delete(id);
			},
			inbox: async () => [...hub.inbox],
			deleteInbox: async (id: string) => {
				hub.deleted.push(id);
				hub.inbox = hub.inbox.filter((r) => r.id !== id);
			},
			roster: async () => hub.roster,
			putRoster: async (roster: string, sig: string) => {
				const r = JSON.parse(roster) as { ts: number };
				if (hub.roster && r.ts <= hub.roster.ts) throw new Error('rollback');
				hub.roster = { roster, sig, sign_pub: '', ts: r.ts };
				return { ts: r.ts };
			},
			grants: async () => hub.grants.map((g) => ({ item_id: g.item_id, node_id: g.node_id, state: 'applied' })),
			putGrants: async (g: typeof hub.grants) => {
				for (const x of g) {
					hub.grants = hub.grants.filter((y) => !(y.item_id === x.item_id && y.node_id === x.node_id));
					hub.grants.push(x);
				}
				return { results: g.map((x) => ({ item_id: x.item_id, node_id: x.node_id, state: 'queued' })) };
			},
			deleteGrant: async (item: string, node: string) => {
				hub.grants = hub.grants.filter((y) => !(y.item_id === item && y.node_id === node));
			}
		}
	};
});


const { saveItem, loadItems, removeItem, ConflictError, uniqueLabel, labelTaken } = await import('$lib/vault/items');
const { MAX_AGENT_LOGINS_PER_RUN, processInbox, inboxToast, isPendingReview, pendingOf, reviewDiff, acceptedPayload } = await import('$lib/vault/inbox');
const { syncShares, syncRoster } = await import('$lib/vault/share');

const U = 'u_test';
const uvk = newUvk();
const keys = deriveKeys(uvk);

const login = (label: string, extra: Partial<LoginPayload> = {}): LoginPayload => ({
	v: 1,
	label,
	url: 'https://shop.example',
	origins: ['https://shop.example'],
	username: 'bob',
	password: 'pw',
	allowed_hosts: ['shop.example'],
	notes: '',
	...extra
});

beforeEach(() => {
	hub.items.clear();
	hub.grants = [];
	hub.inbox = [];
	hub.roster = null;
	hub.deleted = [];
	setRing(U, uvk.slice()); // the ring owns (and zeroes) its copy
});

describe('items against the hub', () => {
	it('create seals with AAD version 1, update reuses the item key and bumps to 2, list decrypts', async () => {
		const a = await saveItem({ type: 'login', payload: login('Shop') });
		expect(a.item.version).toBe(1);
		const wire = hub.items.get(a.item.id) as { ct: string; wrapped_ik: string; blind_site: string };
		expect(wire.blind_site).toBeTruthy();
		// the hub only holds ciphertext
		expect(JSON.stringify(wire)).not.toContain('bob');
		const ik = unwrapIk(uvk, U, a.item.id, 'login', wire.wrapped_ik);
		expect((openPayload(ik, U, a.item.id, 'login', 1, wire.ct) as unknown as LoginPayload).password).toBe('pw');
		const b = await saveItem({ existing: a.item, type: 'login', payload: { ...login('Shop'), password: 'pw2' } });
		expect(b.item.version).toBe(2);
		expect((hub.items.get(a.item.id) as { wrapped_ik: string }).wrapped_ik).toBe(wire.wrapped_ik); // same IK
		const { items, broken } = await loadItems();
		expect(broken).toEqual([]);
		expect((items[0]!.payload as LoginPayload).password).toBe('pw2');
		expect(items[0]!.version).toBe(2);
	});
	it('a stale version is a conflict, labels are unique case-insensitively, delete needs the current version', async () => {
		const a = await saveItem({ type: 'login', payload: login('Shop') });
		await saveItem({ existing: a.item, type: 'login', payload: login('Shop') });
		await expect(saveItem({ existing: a.item, type: 'login', payload: login('Shop') })).rejects.toBeInstanceOf(ConflictError);
		const { items } = await loadItems();
		expect(labelTaken(items, 'sHoP')).toBe(true);
		expect(uniqueLabel(items, 'Shop')).toBe('Shop (2)');
		await expect(saveItem({ type: 'login', payload: login('SHOP'), all: items })).rejects.toThrow(/already have/);
		await expect(removeItem({ id: a.item.id, version: 1 })).rejects.toBeInstanceOf(ConflictError);
		await removeItem({ id: a.item.id, version: 2 });
		expect((await loadItems()).items).toHaveLength(0);
	});
	it('a tampered ciphertext shows up as broken instead of crashing the list', async () => {
		const a = await saveItem({ type: 'note', payload: { v: 1, title: 'N', body: 'x' } });
		const w = hub.items.get(a.item.id) as { ct: string };
		const raw = b64d(w.ct);
		raw[raw.length - 1]! ^= 1;
		w.ct = b64e(raw);
		const { items, broken } = await loadItems();
		expect(items).toHaveLength(0);
		expect(broken).toHaveLength(1);
	});
	it('refuses to read while locked', async () => {
		clearRing();
		await expect(loadItems()).rejects.toThrow(/locked/);
	});
});

describe('inbox', () => {
	it('opens node messages, creates items, de-duplicates by site+user, and deletes the rows', async () => {
		const seal = (m: object) => sealInboxMessage(keys.inboxPub, m as never);
		hub.inbox = [
			{ id: 'r1', node_id: 'n_1', sealed: seal({ type: 'save_login', payload: { origin: 'https://Shop.Example:443/x', username: 'bob', password: 'p1' }, node_id: 'n_1', ts: 1760000000 }) },
			{ id: 'r2', node_id: 'n_1', sealed: seal({ type: 'session', payload: { origin: 'https://shop.example', storage_state: { cookies: [], origins: [] }, captured_at: 5 }, node_id: 'n_1', ts: 1 }) },
			{ id: 'r3', node_id: 'n_1', sealed: seal({ type: 'env', payload: { name: 'API_KEY', value: 'v' }, node_id: 'n_1', ts: 1 }) },
			{ id: 'r4', node_id: 'n_2', sealed: 'AAAA' }, // garbage: dropped
			{ id: 'r5', node_id: 'n_1', sealed: seal({ type: 'save_login', payload: { origin: 'http://insecure.example', username: 'x', password: 'y' }, node_id: 'n_1', ts: 1 }) } // bad origin: dropped
		];
		const s = await processInbox([]);
		expect([s.logins, s.sessions, s.env, s.skipped]).toEqual([1, 1, 1, 2]);
		expect(hub.inbox).toEqual([]);
		expect(hub.deleted.sort()).toEqual(['r1', 'r2', 'r3', 'r4', 'r5']);
		const { items } = await loadItems();
		const lg = items.find((i) => i.type === 'login')!.payload as LoginPayload;
		expect(lg.origins).toEqual(['https://shop.example']);
		expect(lg.scope).toEqual('all');
		expect((lg as unknown as Record<string, unknown>).source).toBe('agent');
		expect((lg as unknown as Record<string, unknown>).source_node).toBe('n_1');
		expect(items.find((i) => i.type === 'env')!.label).toBe('API_KEY');
		expect(inboxToast(s)).toBe('1 login and 1 session and 1 key saved by your servers were added');
		// same site + user with a different password: NEVER overwrites; a pending-review item (not shared) is created
		hub.inbox = [{ id: 'r6', node_id: 'n_1', sealed: seal({ type: 'save_login', payload: { origin: 'https://shop.example', username: 'bob', password: 'p2' }, node_id: 'n_1', ts: 2 }) }];
		const rv = await processInbox(items);
		expect(rv.review).toBe(1);
		expect(inboxToast(rv)).toBe('1 change from your servers needs your review');
		const again = (await loadItems()).items.filter((i) => i.type === 'login');
		expect(again).toHaveLength(2);
		const kept = again.find((i) => !isPendingReview(i))!;
		const pend = again.find((i) => isPendingReview(i))!;
		expect((kept.payload as LoginPayload).password).toBe('p1');
		expect(pend.payload.scope).toEqual([]);
		expect(pendingOf(pend)!.replaces).toBe(kept.id);
		expect(reviewDiff(kept, pend)[0]!.to).toContain('new password');
		// a second proposal replaces the pending one instead of piling up; the same password again is a no-op
		hub.inbox = [{ id: 'r7', node_id: 'n_1', sealed: seal({ type: 'save_login', payload: { origin: 'https://shop.example', username: 'bob', password: 'p3' }, node_id: 'n_1', ts: 3 }) }];
		await processInbox(again);
		hub.inbox = [{ id: 'r8', node_id: 'n_1', sealed: seal({ type: 'save_login', payload: { origin: 'https://shop.example', username: 'bob', password: 'p1' }, node_id: 'n_1', ts: 4 }) }];
		const same = await processInbox(again);
		expect(same.review ?? 0).toBe(0);
		const after = (await loadItems()).items.filter((i) => i.type === 'login');
		expect(after).toHaveLength(2);
		const pend2 = after.find((i) => isPendingReview(i))!;
		expect((pend2.payload as LoginPayload).password).toBe('p3');
		// accepting keeps the old password in history
		const acc = acceptedPayload(kept, pend2) as unknown as LoginPayload & { previous_passwords: { password: string }[] };
		expect(acc.password).toBe('p3');
		expect(acc.previous_passwords[0]!.password).toBe('p1');
		expect(inboxToast({ logins: 2, sessions: 0, env: 0, skipped: 0, items: [] })).toBe('2 logins saved by your servers were added');
	});
	it('shares at most 20 brand-new agent logins per run; the rest stay unshared', async () => {
		const seal = (m: object) => sealInboxMessage(keys.inboxPub, m as never);
		hub.inbox = Array.from({ length: MAX_AGENT_LOGINS_PER_RUN + 2 }, (_, n) => ({
			id: `c${n}`,
			node_id: 'n_1',
			sealed: seal({ type: 'save_login', payload: { origin: `https://cap${n}.example`, username: 'u', password: 'pw' }, node_id: 'n_1', ts: 1 })
		}));
		const s = await processInbox([]);
		expect(s.logins).toBe(MAX_AGENT_LOGINS_PER_RUN + 2);
		const scopes = s.items.map((i) => (i.payload as LoginPayload).scope);
		expect(scopes.filter((x) => x === 'all')).toHaveLength(MAX_AGENT_LOGINS_PER_RUN);
		expect(scopes.filter((x) => Array.isArray(x) && x.length === 0)).toHaveLength(2);
	});
});

describe('roster + grants', () => {
	const node = async (seedByte: number) => {
		const kp = sodiumNow().crypto_box_seed_keypair(new Uint8Array(32).fill(seedByte));
		const pub = b64e(kp.publicKey);
		return { kp, n: { id: `n_${seedByte}`, fp: await vaultFingerprint(pub), pub_b64: pub } };
	};
	it('signs a roster only when the pinned set changes and increases ts strictly', async () => {
		const a = await node(1);
		expect(await syncRoster([a.n], 1000)).toBe(true);
		const r1 = parseRoster(hub.roster!.roster);
		expect(verifyRoster(hub.roster!.roster, hub.roster!.sig, b64e(keys.signPub))).toBe(true);
		expect(r1.inbox_pub).toBe(b64e(keys.inboxPub));
		hub.roster!.sign_pub = b64e(keys.signPub);
		expect(await syncRoster([a.n], 2000)).toBe(false); // unchanged
		const b = await node(2);
		expect(await syncRoster([a.n, b.n], 500)).toBe(true); // clock behind: ts still > previous
		expect(parseRoster(hub.roster!.roster).ts).toBe(1001);
		expect(parseRoster(hub.roster!.roster).nodes.map((n) => n.id)).toEqual(['n_1', 'n_2']);
	});
	it('seals item keys only to in-scope pinned nodes and rotates the key when a node loses access', async () => {
		const a = await node(1);
		const b = await node(2);
		const all = await saveItem({ type: 'login', payload: login('All', { scope: 'all' }) });
		const sel = await saveItem({ type: 'env', payload: { v: 1, label: 'Sel', name: 'K', value: 'v', allowed_hosts: [], notes: '', scope: ['n_1'] } });
		const items = [all.item, sel.item];
		const r = await syncShares(items, [a.n, b.n]);
		expect(r.rosterUpdated).toBe(true);
		const key = (id: string, nid: string) => hub.grants.find((g) => g.item_id === id && g.node_id === nid);
		expect(key(all.item.id, 'n_1')).toBeTruthy();
		expect(key(all.item.id, 'n_2')).toBeTruthy();
		expect(key(sel.item.id, 'n_1')).toBeTruthy();
		expect(key(sel.item.id, 'n_2')).toBeUndefined();
		// the node can open its sealed key and read the item with the documented AAD (stored version)
		const g = key(all.item.id, 'n_1')!;
		// sealed_ik is the 80-byte sealed box followed by an Ed25519 signature over the grant (node verifies it)
		expect(b64d(g.sealed_ik).length).toBe(80 + 64);
		const w0 = hub.items.get(all.item.id) as { ct: string; version: number };
		const gm = grantMessage(U, all.item.id, 'login', w0.version, 'n_1', b64d(w0.ct), b64d(g.sealed_ik).subarray(0, 80));
		expect(sodiumNow().crypto_sign_verify_detached(b64d(g.sealed_ik).subarray(80), utf8(gm), keys.signPub)).toBe(true);
		const ik = sodiumNow().crypto_box_seal_open(b64d(g.sealed_ik).subarray(0, 80), a.kp.publicKey, a.kp.privateKey);
		const w = hub.items.get(all.item.id) as { ct: string; version: number };
		expect(g.version).toBe(w.version);
		expect((openPayload(ik, U, all.item.id, 'login', w.version, w.ct) as unknown as LoginPayload).label).toBe('All');
		// idempotent
		const r2 = await syncShares(items, [a.n, b.n]);
		expect(r2.granted).toBe(0);
		// narrow scope to n_2 only: n_1 is revoked, the item key rotates, n_2 gets a fresh grant for the new version
		const before = (hub.items.get(sel.item.id) as { wrapped_ik: string; version: number });
		const oldIk = unwrapIk(uvk, U, sel.item.id, 'env', before.wrapped_ik);
		const narrowed = { ...sel.item, payload: { ...sel.item.payload, scope: ['n_2'] } } as typeof sel.item;
		const list = [all.item, narrowed];
		const r3 = await syncShares(list, [a.n, b.n]);
		expect(r3.revoked).toBe(1);
		expect(key(sel.item.id, 'n_1')).toBeUndefined();
		const after = hub.items.get(sel.item.id) as { wrapped_ik: string; version: number; ct: string };
		expect(after.version).toBe(before.version + 1);
		const newIk = unwrapIk(uvk, U, sel.item.id, 'env', after.wrapped_ik);
		expect(newIk).not.toEqual(oldIk);
		const g2 = key(sel.item.id, 'n_2')!;
		expect(g2.version).toBe(after.version);
		expect(sodiumNow().crypto_box_seal_open(b64d(g2.sealed_ik).subarray(0, 80), b.kp.publicKey, b.kp.privateKey)).toEqual(newIk);
		// the revoked node's old key cannot open the new ciphertext
		expect(() => openPayload(oldIk, U, sel.item.id, 'env', after.version, after.ct)).toThrow();
	});
});
