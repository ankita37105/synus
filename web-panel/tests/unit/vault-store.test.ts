// @vitest-environment node
// End to end of the vault store against an in-memory hub that verifies handshake signatures like the real one.
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { loadSodium } from '$lib/vault/sodium';
import { b64d, b64e, canonicalJson, utf8 } from '$lib/vault/encoding';

await loadSodium();
(globalThis as unknown as { location: { origin: string } }).location = { origin: 'https://hub.example' };

vi.mock('$lib/vault/kdf', async (orig) => ({ ...(await orig<typeof import('$lib/vault/kdf')>()), isMobileProfile: () => true }));
vi.mock('$lib/state/app.svelte', () => ({ app: { user: { id: 'u_test' }, nodes: [], secrets: [] } }));
vi.mock('$lib/state/toast.svelte', () => ({ toast: { ok: vi.fn(), info: vi.fn(), warn: vi.fn(), err: vi.fn() } }));
vi.mock('$lib/api/client', () => {
	class ApiError extends Error {
		status: number;
		code: string;
		constructor(s: number, c: string, m: string) {
			super(m);
			this.status = s;
			this.code = c;
		}
	}
	return { ApiError, errMessage: (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong.'), request: vi.fn() };
});

const h = vi.hoisted(() => ({
	state: null as null | { sign_pub: string; inbox_pub: string; lock_state: 'ok' | 'reverify'; open_until: number | null },
	wraps: [] as { id: string; kind: string; params: Record<string, unknown>; wrapped_uvk: string }[],
	device: null as null | { id: string; spki: string },
	hs: new Map<string, string>(),
	items: new Map<string, Record<string, unknown>>(),
	open: false,
	forgeNext: false,
	weaken: false,
	cancelCalls: [] as unknown[][],
	cancelFails: false,
	hubUvk: null as null | string,
	hubAvailable: true,
	putCalls: 0,
	hubFails: false,
	resets: 0
}));

vi.mock('$lib/api/pvault', async () => {
	const { ApiError } = await import('$lib/api/client');
	const { b64d: dec, b64e: enc, canonicalJson: canon, utf8: u8 } = await import('$lib/vault/encoding');
	// a signed-in session is an open session: the hub no longer answers 423 vault_locked or 403 vault_closed
	const need = () => {};
	return {
		setVaultHooks: () => {},
		accountSecurity: {},
		pvault: {
			recoveryCancel: async (...a: unknown[]) => {
				h.cancelCalls.push(a);
				if (h.cancelFails) throw new ApiError(403, 'invalid_token', 'that cancel link is not valid');
				return { status: 'cancelled' };
			},
			hubWrap: async () => {
				if (!h.hubAvailable) throw new ApiError(503, 'hub_wrap_unavailable', 'no master key');
				if (h.hubFails || !h.hubUvk) throw new ApiError(404, 'no_hub_wrap', 'none');
				return { uvk: h.hubUvk };
			},
			putHubWrap: async (uvk: string) => {
				if (!h.hubAvailable) throw new ApiError(503, 'hub_wrap_unavailable', 'no master key');
				h.putCalls++;
				h.hubUvk = uvk;
				return { ok: true };
			},
			state: async () => ({
				initialized: !!h.state,
				lock_state: 'ok',
				strict: false,
				open_until: h.state ? 4102444800 : null,
				has_hub_wrap: !!h.hubUvk,
				hub_wrap_available: h.hubAvailable,
				has_email: false,
				has_2fa: false,
				devices: h.device ? 1 : 0,
				keywraps: h.wraps.length,
				mailer: false,
				recovery_pending: false,
				idle_lock_s: 0,
				enroll_until: null,
				sign_pub: h.state?.sign_pub ?? null,
				inbox_pub: h.state?.inbox_pub ?? null
			}),
			setup: async (b: { sign_pub: string; inbox_pub: string; hub_uvk?: string; device: { id: string; pub_spki: string }; keywrap?: { id: string; kind: string; params: Record<string, unknown>; wrapped_uvk: string } }) => {
				if (!b.keywrap && (!b.hub_uvk || !h.hubAvailable)) throw new ApiError(400, 'invalid_request', 'needs a wrap');
				if (dec(b.device.pub_spki).length !== 91) throw new ApiError(400, 'invalid_request', 'spki');
				h.state = { sign_pub: b.sign_pub, inbox_pub: b.inbox_pub, lock_state: 'ok', open_until: Math.floor(Date.now() / 1000) + 600 };
				h.device = { id: b.device.id, spki: b.device.pub_spki };
				if (b.keywrap) h.wraps.push(b.keywrap);
				if (b.hub_uvk) h.hubUvk = b.hub_uvk;
				h.open = true;
				return { device_id: b.device.id, keywrap_id: b.keywrap?.id ?? 'hub' };
			},
			lock: async () => {
				h.open = false;
			},
			reset: async () => {
				h.resets++;
				const n = h.items.size;
				h.state = null;
				h.wraps = [];
				h.device = null;
				h.hubUvk = null;
				h.items.clear();
				return { ok: true, items_deleted: n };
			},
			keywraps: async () => {
				need();
				return h.wraps.map((w) => (h.weaken && w.kind === 'passphrase' ? { ...w, params: { ...w.params, opslimit: 1 } } : w));
			},
			addKeywrap: async (w: (typeof h.wraps)[number]) => {
				need();
				if (w.kind === 'recovery') h.wraps = h.wraps.filter((x) => x.kind !== 'recovery');
				h.wraps.push(w);
				return w;
			},
			deleteKeywrap: async () => {},
			items: async () => {
				need();
				return [...h.items.values()];
			},
			putItem: async (id: string, b: { type: string; version: number; ct: string; wrapped_ik: string }) => {
				need();
				const stored = { id, type: b.type, version: b.version + 1, ct: b.ct, wrapped_ik: b.wrapped_ik, created_at: 1, updated_at: 2 };
				h.items.set(id, stored);
				return stored;
			},
			deleteItem: async () => {},
			inbox: async () => [],
			nodeKeys: async () => [],
			grants: async () => [],
			roster: async () => null,
			putRoster: async () => ({ ts: 1 }),
			handshakeBegin: async (device_id: string) => {
				const iat = Math.floor(Date.now() / 1000);
				const hid = enc(crypto.getRandomValues(new Uint8Array(16)));
				const challenge = canon({ device_id, exp: iat + 30, hid, iat, nonce: enc(crypto.getRandomValues(new Uint8Array(32))), origin: 'https://hub.example', sid: 'x', user_id: 'u_test', v: 1 });
				h.hs.set(hid, challenge);
				return { handshake_id: hid, challenge, expires_at: iat + 30, strict: false, passkey_request: null };
			},
			handshakeComplete: async (b: { handshake_id: string; device_id: string; sig: string }) => {
				const challenge = h.hs.get(b.handshake_id)!;
				const pub = await crypto.subtle.importKey('spki', dec(h.device!.spki) as BufferSource, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
				const sig = dec(b.sig);
				const ok = sig.length === 64 && b.device_id === h.device!.id && !h.forgeNext && (await crypto.subtle.verify({ name: 'ECDSA', hash: 'SHA-256' }, pub, sig as BufferSource, u8(challenge) as BufferSource));
				if (!ok) {
					h.state!.lock_state = 'reverify';
					h.open = false;
					throw new ApiError(423, 'vault_locked', 'locked');
				}
				h.open = true;
				h.state!.open_until = Math.floor(Date.now() / 1000) + 600;
				return { open_until: h.state!.open_until, lock_state: 'ok', device_id: b.device_id };
			}
		}
	};
});

const { vault } = await import('$lib/vault/vault.svelte');
const { hasRing } = await import('$lib/vault/session');
const { forgetDevice } = await import('$lib/vault/device');
const { parseRecoveryCode } = await import('$lib/vault/crypto');

const PASS = 'correct horse battery staple';

beforeEach(async () => {
	h.state = null;
	h.wraps = [];
	h.device = null;
	h.hs.clear();
	h.items.clear();
	h.open = false;
	h.forgeNext = false;
	h.weaken = false;
	h.hubUvk = null;
	h.hubAvailable = true;
	h.putCalls = 0;
	h.hubFails = false;
	h.resets = 0;
	await vault.lock();
	await forgetDevice('u_test');
	vault.status = 'loading';
});

describe('vault store', () => {
	it('sets up (device + passphrase wrap + hub wrap + one-time recovery code), and a "reload" reopens silently with no prompt', async () => {
		h.hubAvailable = false; // the passphrase wizard is only the fallback for a hub without a master key
		await vault.refresh();
		expect(vault.status).toBe('not_setup');
		h.hubAvailable = true;
		const { recoveryCode } = await vault.setup(PASS);
		expect(recoveryCode).toMatch(/^([0-9A-Z]{4}-){7}[0-9A-Z]{4}$/);
		expect(vault.status).toBe('open');
		expect(vault.wizard).toBe(true);
		expect(h.wraps.map((w) => w.kind).sort()).toEqual(['passphrase', 'recovery']);
		// setup hands the hub the key so every signed-in browser opens by itself
		expect(h.hubUvk).toBeTruthy();
		expect(h.putCalls).toBe(1);
		// the passphrase and the recovery code never reach the hub
		expect(JSON.stringify(h.wraps)).not.toContain(PASS);
		expect(h.hubUvk).not.toContain(PASS);
		vault.finishWizard();
		const item = await vault.save({ type: 'note', payload: { v: 1, title: 'Wifi', body: 'hunter2' } });
		expect(item.version).toBe(1);
		await vault.lock(); // what a fresh tab looks like: no keys in memory
		expect(hasRing()).toBe(false);
		expect(vault.items).toEqual([]);
		vault.status = 'loading';
		await vault.refresh();
		expect(vault.status).toBe('open');
		expect(vault.items.map((i) => i.label)).toEqual(['Wifi']);
	}, 60000);

	it('silent hub-wrap open: a browser with no device wrap and no prompt opens from the hub', async () => {
		await vault.setup(PASS);
		vault.finishWizard();
		await vault.save({ type: 'note', payload: { v: 1, title: 'Other browser', body: 'x' } });
		// a different browser: no device key at all, only the signed-in session
		await vault.lock();
		await forgetDevice('u_test');
		vault.status = 'loading';
		await vault.refresh();
		expect(vault.trusted).toBe(false);
		expect(vault.status).toBe('open');
		expect(vault.items.map((i) => i.label)).toEqual(['Other browser']);
		expect(vault.error).toBe('');
	}, 60000);

	it('a browser that opened the vault another way deposits the hub wrap once, then stops', async () => {
		await vault.setup(PASS);
		vault.finishWizard();
		h.hubUvk = null; // an account from before the hub wrap existed
		h.putCalls = 0;
		await vault.lock();
		vault.status = 'loading';
		await vault.refresh(); // the device wrap opens it, and the hub gets the key
		expect(vault.status).toBe('open');
		await vi.waitFor(() => expect(h.putCalls).toBe(1));
		expect(h.hubUvk).toBeTruthy();
		await vault.lock();
		vault.status = 'loading';
		await vault.refresh(); // now the hub wrap opens it: no second deposit
		expect(vault.status).toBe('open');
		expect(h.putCalls).toBe(1);
	}, 60000);

	it('with no hub wrap and no device wrap the one-time card shows, and the passphrase on any browser opens and deposits', async () => {
		await vault.setup(PASS);
		vault.finishWizard();
		h.hubUvk = null;
		h.putCalls = 0;
		await vault.lock();
		await forgetDevice('u_test');
		vault.status = 'loading';
		await vault.refresh();
		expect(vault.status).toBe('locked');
		expect(hasRing()).toBe(false);
		await expect(vault.openWithPassphrase('wrong wrong wrong wrong')).rejects.toThrow(/not right/);
		expect(vault.status).toBe('locked');
		await vault.openWithPassphrase(PASS); // no trusted device, no handshake, no email proof
		expect(vault.status).toBe('open');
		await vi.waitFor(() => expect(h.putCalls).toBe(1));
	}, 60000);

	it('opens with the recovery code; weakened hub params are refused', async () => {
		const { recoveryCode } = await vault.setup(PASS);
		vault.finishWizard();
		h.hubUvk = null;
		await vault.lock();
		await vault.openWithRecoveryCode(recoveryCode.toLowerCase());
		expect(vault.status).toBe('open');
		await vault.lock();
		h.weaken = true;
		await expect(vault.openWithPassphrase(PASS)).rejects.toThrow(/too weak/);
		expect(hasRing()).toBe(false);
		expect(parseRecoveryCode(recoveryCode).length).toBe(20);
	}, 60000);

	it('a hub without a master key (503) falls back to the per-browser flow and never errors the user', async () => {
		h.hubAvailable = false;
		await vault.setup(PASS);
		vault.finishWizard();
		expect(h.hubUvk).toBeNull();
		await vault.lock();
		vault.status = 'loading';
		await vault.refresh(); // the device wrap still opens it
		expect(vault.status).toBe('open');
		await vault.lock();
		await forgetDevice('u_test');
		vault.status = 'loading';
		await vault.refresh();
		expect(vault.status).toBe('locked');
		expect(vault.error).toBe('');
	}, 60000);

	it('creates the vault by itself on first need: no passphrase, no recovery code, hub wrap + device wrap, open', async () => {
		await vault.refresh();
		expect(vault.status).toBe('open');
		expect(vault.wizard).toBe(false);
		expect(vault.trusted).toBe(true);
		expect(h.wraps).toEqual([]); // no passphrase or recovery wrap
		expect(h.hubUvk).toBeTruthy();
		const item = await vault.save({ type: 'note', payload: { v: 1, title: 'First', body: 'x' } });
		expect(item.version).toBe(1);
		// another browser (no device wrap) opens it silently
		await vault.lock();
		await forgetDevice('u_test');
		vault.status = 'loading';
		await vault.refresh();
		expect(vault.status).toBe('open');
		expect(vault.items.map((i) => i.label)).toEqual(['First']);
		expect(h.resets).toBe(0);
	}, 60000);

	it('without a master key on the hub the setup wizard stays the fallback', async () => {
		h.hubAvailable = false;
		await vault.refresh();
		expect(vault.status).toBe('not_setup');
		expect(h.state).toBeNull();
	}, 60000);

	it('fresh-vault reset: a locked-out account deletes the old vault and gets a new no-passphrase one', async () => {
		await vault.setup(PASS);
		vault.finishWizard();
		await vault.save({ type: 'note', payload: { v: 1, title: 'Old', body: 'x' } });
		// the old-domain case: no hub wrap, no device key
		h.hubUvk = null;
		await vault.lock();
		await forgetDevice('u_test');
		vault.status = 'loading';
		h.hubAvailable = true;
		// locked-out: the first refresh would auto-open nothing, so it stays locked
		await vault.refresh();
		expect(vault.status).toBe('locked');
		expect(await vault.countOldItems()).toBe(1);
		await vault.startFreshVault();
		expect(h.resets).toBe(1);
		expect(vault.status).toBe('open');
		expect(vault.items).toEqual([]);
		expect(h.wraps).toEqual([]);
		expect(h.hubUvk).toBeTruthy();
		expect(h.items.size).toBe(0);
	}, 60000);

	it('has no idle lock and no user-facing lock', () => {
		expect((vault as unknown as { idleSeconds?: number }).idleSeconds).toBeUndefined();
		expect((vault as unknown as { setIdle?: unknown }).setIdle).toBeUndefined();
	});

	it('never writes plaintext or keys to web storage', async () => {
		const store: Record<string, string> = {};
		(globalThis as unknown as { localStorage: unknown }).localStorage = { getItem: (k: string) => store[k] ?? null, setItem: (k: string, v: string) => (store[k] = v), removeItem: (k: string) => delete store[k] };
		await vault.setup(PASS);
		await vault.save({ type: 'note', payload: { v: 1, title: 'N', body: 'topsecretbody' } });
		expect(JSON.stringify(store)).not.toContain('topsecretbody');
		expect(JSON.stringify(store)).not.toContain(PASS);
		delete (globalThis as unknown as { localStorage?: unknown }).localStorage;
		vault.finishWizard();
		void b64d;
		void b64e;
		void canonicalJson;
		void utf8;
	}, 60000);

	describe('emailed cancel-recovery link', () => {
		const setUrl = (search: string) => {
			const g = globalThis as unknown as { location: unknown; history: unknown };
			g.location = { origin: 'https://hub.example', pathname: '/chat', search, hash: '' };
			const replaced: string[] = [];
			g.history = { state: null, replaceState: (_s: unknown, _t: string, url: string) => replaced.push(url) };
			return replaced;
		};
		it('cancels once with the id and token, shows a banner, strips only those params', async () => {
			h.cancelCalls = [];
			h.cancelFails = false;
			const replaced = setUrl('?settings=vault&cancel_recovery=rec_1&token=abc.def');
			await Promise.all([vault.consumeCancelLink(), vault.consumeCancelLink()]);
			await vault.consumeCancelLink();
			expect(h.cancelCalls).toEqual([['rec_1', 'abc.def']]);
			expect(vault.cancelBanner?.kind).toBe('ok');
			expect(vault.cancelBanner?.text).toContain('cancelled');
			expect(replaced).toEqual(['/chat?settings=vault']);
		});
		it('does nothing without both params', async () => {
			h.cancelCalls = [];
			vault.cancelBanner = null;
			const replaced = setUrl('?settings=vault&cancel_recovery=rec_1');
			await vault.consumeCancelLink();
			expect(h.cancelCalls).toEqual([]);
			expect(replaced).toEqual([]);
			expect(vault.cancelBanner).toBeNull();
		});
	});
});
