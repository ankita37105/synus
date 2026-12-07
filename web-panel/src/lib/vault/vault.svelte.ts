// Private Vault session store. Keys live only in ./session (memory); this holds UI state and orchestrates
// opening, items and sharing. Nothing secret is written to any web storage.
//
// A valid login session opens the vault on any browser (owner decision): the hub keeps the vault key sealed under
// its master key (the "hub wrap"). refresh() fetches it and opens silently. A browser that can open the vault some
// other way (device wrap, passphrase, recovery code, passkey) while no hub wrap exists yet deposits it once, so every
// signed-in browser opens after that. There is no idle lock, no 10 minute window and no Lock button.
import { ApiError, errMessage } from '$lib/api/client';
import { accountSecurity, pvault, type PvDevice, type PvKeywrap, type PvNodeKey, type PvState } from '$lib/api/pvault';
import { app } from '$lib/state/app.svelte';
import { toast } from '$lib/state/toast.svelte';
import {
	createPasskeyWrap,
	buildRecoveryFrame,
	createPassphraseWrap,
	createRecoveryWrap,
	formatRecoveryCode,
	newRecoveryRaw,
	newUvk,
	parseRecoveryCode,
	sealUvkToNode,
	unwrapPasskey,
	unwrapPassphrase,
	unwrapRecovery,
	vaultFingerprint,
	VaultError,
	zero,
	type Keywrap
} from './crypto';
import { b64d, b64e, utf8 } from './encoding';
import { createDevice, forgetDevice, hasDevice, loadDeviceUvk, saveDeviceWrap, deviceMeta } from './device';
import { evalPrf, assertPasskey, registerPasskey } from './passkey';
import { loadSodium, sodiumNow } from './sodium';
import { clearRing, getRing, hasRing, setRing } from './session';
import { signTrust } from './trust';
import { loadItems, removeItem, saveItem, type BrokenItem, type SaveOpts, type VaultItem } from './items';
import { processInbox, inboxToast } from './inbox';
import { describeNodeKeys, pinnedNodes, syncShares, type NodeVaultInfo } from './share';
import { vaultPins } from './pins.svelte';
import { describeDevice } from './util';
import { parseCancelParams, stripCancelParams } from './recovery-link';

export type VaultStatus = 'loading' | 'not_setup' | 'locked' | 'opening' | 'open' | 'reverify' | 'enroll' | 'error';

const userId = () => {
	const id = app.user?.id;
	if (!id) throw new VaultError('no_user', 'Sign in first.');
	return id;
};

class VaultStore {
	status = $state<VaultStatus>('loading');
	hub = $state<PvState | null>(null);
	items = $state<VaultItem[]>([]);
	broken = $state<BrokenItem[]>([]);
	error = $state('');
	busy = $state(false);
	/** keep the setup wizard on screen after the vault became open */
	wizard = $state(false);
	trusted = $state(false);
	openUntil = $state(0);
	nodeInfo = $state<NodeVaultInfo[]>([]);
	sharing = $state(false);
	/** setup wizard progress (memory only, so the recovery code can be shown again if the panel re-renders) */
	wizardStep = $state<'recovery' | 'passkey' | 'servers'>('recovery');
	pendingRecovery = $state('');
	/** result of the emailed "cancel recovery" link, shown as a banner on the vault settings */
	cancelBanner = $state<{ kind: 'ok' | 'err'; text: string } | null>(null);
	private cancelRan = false;

	private leaseTimer: ReturnType<typeof setInterval> | null = null;
	private openingPromise: Promise<void> | null = null;

	get isOpen() {
		return this.status === 'open';
	}

	// ---------- state ----------

	async refresh(): Promise<void> {
		if (!app.user) return;
		try {
			await loadSodium();
			const hub = await pvault.state();
			this.hub = hub;
			this.error = '';
			if (!hub.initialized) {
				// New accounts never see a passphrase: with a master key on the hub the vault is created on first need.
				if (hub.hub_wrap_available) {
					try {
						await this.createWithoutPassphrase();
						return;
					} catch {
						/* fall back to the setup wizard below */
					}
				}
				this.status = 'not_setup';
				return;
			}
			this.trusted = await hasDevice(userId());
			if (hasRing()) {
				this.status = 'open';
				this.openUntil = hub.open_until ?? 0;
				this.afterAlreadyOpen();
				return;
			}
			// A signed-in session is enough: open silently from the hub wrap, or from this browser's own device wrap.
			await this.openSilently().catch(() => {});
			this.error = '';
			if (!hasRing()) this.status = 'locked';
		} catch (e) {
			this.error = errMessage(e);
			if (this.status === 'loading') this.status = 'error';
		}
	}

	private creating: Promise<void> | null = null;

	/**
	 * Creates the vault with no passphrase and no recovery code: fresh keys, a device wrap for this browser, and the
	 * key handed to the hub (the only wrap). Every signed-in browser opens it afterwards.
	 */
	createWithoutPassphrase(): Promise<void> {
		if (this.creating) return this.creating;
		this.creating = (async () => {
			const uid = userId();
			await loadSodium();
			let deviceCreated = false;
			try {
				const uvk = newUvk();
				const ring = setRing(uid, uvk);
				const dev = await createDevice(uid);
				deviceCreated = true;
				await saveDeviceWrap(uid, uvk);
				await pvault.setup({
					sign_pub: b64e(ring.keys.signPub),
					inbox_pub: b64e(ring.keys.inboxPub),
					strict: false,
					device: { id: dev.device_id, name: describeDevice(), pub_spki: dev.pub_spki },
					hub_uvk: b64e(uvk)
				});
				this.trusted = true;
				this.hub = await pvault.state();
				this.items = [];
				this.broken = [];
				this.wizard = false;
				this.error = '';
				this.status = 'open';
				this.openUntil = this.hub?.open_until ?? 0;
				this.startLeaseTimer();
			} catch (e) {
				clearRing();
				if (deviceCreated) await forgetDevice(uid);
				throw e;
			}
		})().finally(() => {
			this.creating = null;
		});
		return this.creating;
	}

	/** How many saved items a reset would delete (live items only; the hub holds them as ciphertext). */
	async countOldItems(): Promise<number> {
		const list = await pvault.items();
		return list.filter((i) => !i.deleted).length;
	}

	/**
	 * Fresh-vault reset for an account that can no longer open its vault (no hub wrap, no device key, no passphrase):
	 * deletes the old vault at the hub, forgets this browser's device key, then creates a new no-passphrase vault.
	 */
	async startFreshVault(): Promise<void> {
		const uid = userId();
		await pvault.reset();
		await forgetDevice(uid);
		this.trusted = false;
		this.dropKeys();
		this.hub = null;
		this.status = 'loading';
		await this.refresh();
		if ((this.status as VaultStatus) !== 'open') throw new VaultError('create_failed', this.error || 'The new vault could not be created. Try again.');
	}

	/** Open without asking: hub wrap first, else this browser's device wrap. Throws when neither works. */
	private openSilently(): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			if (this.hub?.has_hub_wrap) {
				const uvk = await this.fetchHubUvk();
				if (uvk) {
					await this.finishOpen(uvk);
					return;
				}
			}
			const uvk = await loadDeviceUvk(uid);
			if (!uvk) throw new VaultError('no_wrap', 'Open your vault once on this account.');
			try {
				await this.finishOpen(uvk);
			} catch (e) {
				clearRing();
				zero(uvk);
				throw e;
			}
		});
	}

	/** The hub-sealed vault key for this session, or null when the hub has none (or cannot open it). */
	private async fetchHubUvk(): Promise<Uint8Array | null> {
		try {
			const r = await pvault.hubWrap();
			const raw = b64d(r.uvk);
			return raw.length === 32 ? raw : null;
		} catch {
			return null;
		}
	}

	/** Give the hub the vault key (sealed there under its master key) so every signed-in browser opens without a prompt. */
	private async depositHubWrap(uvk: Uint8Array): Promise<void> {
		if (!this.hub || this.hub.has_hub_wrap || this.hub.hub_wrap_available === false) return;
		try {
			await pvault.putHubWrap(b64e(uvk));
			this.hub = { ...this.hub, has_hub_wrap: true };
		} catch {
			/* 503 (no master key on this hub) or a transient error: the per-browser unlock keeps working */
		}
	}

	private dropKeys() {
		clearRing();
		this.items = [];
		this.broken = [];
		this.stopLeaseTimer();
	}

	// ---------- opening ----------

	/** Opens from this browser's device wrap (no hub round trip for the key). */
	async openTrusted(): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			const uvk = await loadDeviceUvk(uid);
			if (!uvk) throw new VaultError('no_device_wrap', 'This browser does not have a saved key. Use your passphrase instead.');
			try {
				await this.finishOpen(uvk);
			} catch (e) {
				clearRing();
				zero(uvk);
				throw e;
			}
		});
	}

	private guardOpen(fn: () => Promise<void>): Promise<void> {
		if (this.openingPromise) return this.openingPromise;
		this.busy = true;
		this.error = '';
		const prev = this.status;
		if (prev === 'locked') this.status = 'opening';
		this.openingPromise = fn()
			.catch((e) => {
				if (this.status === 'opening') this.status = prev === 'opening' ? 'locked' : prev;
				this.error = errMessage(e);
				throw e;
			})
			.finally(() => {
				this.busy = false;
				this.openingPromise = null;
			});
		return this.openingPromise;
	}

	private async finishOpen(uvk: Uint8Array): Promise<void> {
		const uid = userId();
		setRing(uid, uvk);
		// make sure this browser keeps a local wrap so the next open is silent even without the hub wrap
		if (this.trusted) await saveDeviceWrap(uid, uvk).catch(() => {});
		const { items, broken } = await loadItems();
		this.items = items;
		this.broken = broken;
		this.status = 'open';
		this.openUntil = this.hub?.open_until ?? 0;
		void this.depositHubWrap(uvk);
		this.startLeaseTimer();
		void this.afterOpen();
	}

	/** The vault was already open in this tab (a second component called refresh): make sure the hub holds the wrap. */
	private afterAlreadyOpen() {
		if (this.hub && !this.hub.has_hub_wrap && hasRing()) void this.depositHubWrap(getRing().uvk);
	}

	/** Inbox + sharing run in the background after every open. They never block the UI. */
	private async afterOpen() {
		try {
			const s = await processInbox(this.items);
			if (s.items.length) {
				const ids = new Set(s.items.map((i) => i.id));
				this.items = [...this.items.filter((i) => !ids.has(i.id)), ...s.items];
				const msg = inboxToast(s);
				if (msg) toast.ok(msg);
			}
		} catch {
			/* inbox is retried at next unlock */
		}
		await this.share().catch(() => {});
	}

	/** Open with the vault passphrase. Works on any browser: the signed-in session is the only gate. */
	async openWithPassphrase(passphrase: string): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			const uvk = await this.unwrapFromHub((w) => (w.kind === 'passphrase' ? unwrapPassphrase(uid, w as Keywrap, passphrase) : null));
			await this.finishOpen(uvk);
		});
	}
	async openWithRecoveryCode(code: string): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			const raw = parseRecoveryCode(code);
			const uvk = await this.unwrapFromHub((w) => (w.kind === 'recovery' ? unwrapRecovery(uid, w as Keywrap, raw) : null));
			await this.finishOpen(uvk);
		});
	}
	async openWithPasskey(): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			const uvk = await this.unwrapPasskeyFromHub(uid);
			await this.finishOpen(uvk);
		});
	}

	private async unwrapFromHub(try1: (w: PvKeywrap) => Promise<Uint8Array> | Uint8Array | null): Promise<Uint8Array> {
		const wraps = await pvault.keywraps();
		let lastErr: unknown = null;
		let tried = false;
		for (const w of wraps) {
			let r: Promise<Uint8Array> | Uint8Array | null = null;
			try {
				r = try1(w);
				if (r === null) continue;
				tried = true;
				return await r;
			} catch (e) {
				lastErr = e;
				if (e instanceof VaultError && e.code === 'weak_params') throw e;
			}
		}
		if (!tried) throw new VaultError('no_wrap', 'No matching unlock method is set up.');
		throw lastErr instanceof Error ? lastErr : new VaultError('wrong_secret', 'That did not unlock the vault.');
	}

	private async unwrapPasskeyFromHub(uid: string): Promise<Uint8Array> {
		const wraps = (await pvault.keywraps()).filter((w) => w.kind === 'passkey');
		if (!wraps.length) throw new VaultError('no_wrap', 'No passkey is set up for the vault.');
		const { credId, output } = await evalPrf(wraps.map((w) => ({ credId: String(w.params.cred_id), prfSalt: String(w.params.prf_salt) })));
		const w = wraps.find((x) => x.params.cred_id === credId);
		if (!w) throw new VaultError('no_wrap', 'That passkey is not linked to the vault.');
		return unwrapPasskey(uid, w as Keywrap, output);
	}

	// ---------- setup ----------

	async setup(passphrase: string): Promise<{ recoveryCode: string }> {
		const uid = userId();
		await loadSodium();
		this.busy = true;
		this.error = '';
		let deviceCreated = false;
		try {
			const uvk = newUvk();
			const ring = setRing(uid, uvk);
			const wrap = await createPassphraseWrap(uid, uvk, passphrase);
			const dev = await createDevice(uid);
			deviceCreated = true;
			await saveDeviceWrap(uid, uvk);
			await pvault.setup({
				sign_pub: b64e(ring.keys.signPub),
				inbox_pub: b64e(ring.keys.inboxPub),
				strict: false,
				device: { id: dev.device_id, name: describeDevice(), pub_spki: dev.pub_spki },
				keywrap: { id: wrap.id, kind: wrap.kind, params: wrap.params, wrapped_uvk: wrap.wrapped_uvk }
			});
			this.trusted = true;
			// the hub keeps the key sealed under its master key so every signed-in browser opens by itself
			this.hub = await pvault.state().catch(() => this.hub);
			await this.depositHubWrap(uvk);
			// recovery code: shown once, only the wrap is stored
			const raw = newRecoveryRaw();
			const rw = createRecoveryWrap(uid, uvk, raw);
			await pvault.addKeywrap({ id: rw.id, kind: rw.kind, params: rw.params, wrapped_uvk: rw.wrapped_uvk });
			const code = formatRecoveryCode(raw);
			zero(raw);
			this.wizard = true;
			this.wizardStep = 'recovery';
			this.pendingRecovery = code;
			this.openUntil = this.hub?.open_until ?? 0;
			this.status = 'open';
			this.items = [];
			await this.refreshHub();
			return { recoveryCode: code };
		} catch (e) {
			clearRing();
			if (deviceCreated) await forgetDevice(uid);
			throw e;
		} finally {
			this.busy = false;
		}
	}

	finishWizard() {
		this.wizard = false;
		this.pendingRecovery = '';
		void this.refreshHub();
	}

	async refreshHub() {
		try {
			this.hub = await pvault.state();
		} catch {
			/* keep old */
		}
	}

	/**
	 * If the page URL carries ?cancel_recovery=ID&token=..., cancel that recovery once (no login or open vault needed),
	 * show the result and remove both parameters from the address bar. Safe to call from several effects.
	 */
	async consumeCancelLink(): Promise<void> {
		const loc = (globalThis as { location?: { pathname: string; search: string; hash: string } }).location;
		if (!loc || this.cancelRan) return;
		const p = parseCancelParams(loc.search);
		if (!p) return;
		this.cancelRan = true;
		const clean = () => {
			try {
				const h = (globalThis as { history?: History }).history;
				h?.replaceState(h.state, '', stripCancelParams(`${loc.pathname}${loc.search}${loc.hash}`));
			} catch {
				/* address bar only */
			}
		};
		try {
			await pvault.recoveryCancel(p.id, p.token);
			this.cancelBanner = { kind: 'ok', text: "Recovery request cancelled. If that wasn't you, change your password." };
			this.hub = this.hub ? { ...this.hub, recovery_pending: false } : this.hub;
		} catch (e) {
			this.cancelBanner = { kind: 'err', text: `We couldn't cancel that recovery: ${errMessage(e)} If you still want it stopped, sign in and cancel it under Security.` };
		} finally {
			clean();
		}
	}

	// ---------- items ----------

	async save(o: Omit<SaveOpts, 'all'>): Promise<VaultItem> {
		const prevId = o.existing?.id;
		let r;
		try {
			r = await saveItem({ ...o, all: this.items });
		} catch (e) {
			if (e instanceof Error && e.name === 'ConflictError') await this.reloadItems();
			throw e;
		}
		const item = r.item;
		this.items = prevId ? this.items.map((i) => (i.id === item.id ? item : i)) : [...this.items, item];
		void this.share().catch(() => {});
		return item;
	}
	async remove(item: VaultItem): Promise<void> {
		await removeItem(item);
		this.items = this.items.filter((i) => i.id !== item.id);
	}
	async reloadItems() {
		const r = await loadItems();
		this.items = r.items;
		this.broken = r.broken;
	}

	// ---------- servers (roster + grants) ----------

	private async nodeKeys(): Promise<PvNodeKey[]> {
		return pvault.nodeKeys().catch(() => []);
	}
	async loadNodeInfo(): Promise<NodeVaultInfo[]> {
		const keys = await this.nodeKeys();
		this.nodeInfo = await describeNodeKeys(keys, vaultPins.map);
		return this.nodeInfo;
	}
	/** User compared the fingerprint shown here with the one the server prints: remember the key. */
	async pinServer(nodeId: string, pub: string): Promise<void> {
		vaultPins.pin(nodeId, pub);
		await this.loadNodeInfo();
		void this.share().catch(() => {});
	}
	async unpinServer(nodeId: string): Promise<void> {
		vaultPins.unpin(nodeId);
		await this.loadNodeInfo();
		void this.share().catch(() => {});
	}

	/** Reconcile roster and grants with the pinned servers. Safe to call any time while open. */
	async share(): Promise<void> {
		if (!this.isOpen || this.sharing || !hasRing()) return;
		this.sharing = true;
		try {
			const keys = await this.nodeKeys();
			this.nodeInfo = await describeNodeKeys(keys, vaultPins.map);
			const pinned = await pinnedNodes(keys, vaultPins.map);
			await syncShares(this.items, pinned);
		} finally {
			this.sharing = false;
		}
	}

	/** Seal the UVK to a pinned server as a recovery wrap (max 2). */
	async addRecoveryServer(nodeId: string): Promise<void> {
		const { uvk } = getRing();
		const info = this.nodeInfo.find((n) => n.nodeId === nodeId);
		if (!info || info.state !== 'pinned') throw new VaultError('not_pinned', 'Verify this server first.');
		const fp = await vaultFingerprint(info.reportedPub);
		const id = b64e(sodiumNow().randombytes_buf(16));
		await pvault.addKeywrap({ id, kind: 'node', params: { node_id: nodeId, fp }, wrapped_uvk: sealUvkToNode(uvk, info.reportedPub) });
	}

	/** Tell a pinned server its vault may trust my signing key (signed by it; the server checks the signature). */
	async trustServer(nodeId: string): Promise<void> {
		const info = this.nodeInfo.find((n) => n.nodeId === nodeId);
		if (!info || info.state !== 'pinned') throw new VaultError('not_pinned', 'Verify this server first.');
		const { ts, sig } = signTrust(getRing().keys.signSecret, nodeId, info.fp);
		await pvault.trustNode(nodeId, ts, sig);
	}

	/** Deliver the recovery PIN to the server (sealed to its vault key; the hub cannot read it). false = this hub has no route for it yet. */
	async sendRecoveryPin(nodeId: string, pin: string): Promise<boolean> {
		const info = this.nodeInfo.find((n) => n.nodeId === nodeId);
		if (!info || info.state !== 'pinned') throw new VaultError('not_pinned', 'Verify this server first.');
		// signed by the vault signing key: the node refuses a PIN the hub sealed on its own (PVAULT-NODE 6)
		const frame = buildRecoveryFrame(getRing().keys.signSecret, 'set_pin', b64e(sodiumNow().randombytes_buf(16)), { pin }, info.reportedPub);
		try {
			await pvault.recoveryPin(nodeId, frame);
			return true;
		} catch (e) {
			if (e instanceof ApiError && (e.status === 404 || e.status === 405)) return false;
			throw e;
		}
	}

	// ---------- passkeys + recovery ----------

	async addPasskey(name: string, password: string): Promise<{ vaultUnlock: boolean }> {
		const { uvk, userId: uid } = getRing();
		const salt = crypto.getRandomValues(new Uint8Array(32));
		const { options } = await accountSecurity.passkeyBegin(name, password);
		const reg = await registerPasskey(options, salt);
		const done = await accountSecurity.passkeyComplete({ name, credential: reg.credential, prf_enabled: reg.prfEnabled });
		if (!reg.prfEnabled || !done.prf) return { vaultUnlock: false };
		let prf = reg.prfFirst;
		if (!prf) prf = (await evalPrf([{ credId: reg.credIdB64, prfSalt: b64e(salt) }])).output;
		const w = createPasskeyWrap(uid, uvk, prf, reg.credIdB64, salt);
		await pvault.addKeywrap({ id: w.id, kind: w.kind, params: w.params, wrapped_uvk: w.wrapped_uvk, label: name });
		return { vaultUnlock: true };
	}

	/** New recovery code (replaces the old one at the hub). Returns the code to show once. */
	async regenerateRecovery(): Promise<string> {
		const { uvk, userId: uid } = getRing();
		const raw = newRecoveryRaw();
		const w = createRecoveryWrap(uid, uvk, raw);
		await pvault.addKeywrap({ id: w.id, kind: w.kind, params: w.params, wrapped_uvk: w.wrapped_uvk });
		const code = formatRecoveryCode(raw);
		zero(raw);
		return code;
	}

	/** Change passphrase: verify the current one, add the new wrap, then delete the old (never zero wraps). */
	async changePassphrase(current: string, next: string): Promise<void> {
		const { uvk, userId: uid } = getRing();
		const wraps = await pvault.keywraps();
		const old = wraps.find((w) => w.kind === 'passphrase');
		if (old) {
			const check = await unwrapPassphrase(uid, old as Keywrap, current);
			zero(check);
		}
		const w = await createPassphraseWrap(uid, uvk, next);
		await pvault.addKeywrap({ id: w.id, kind: w.kind, params: w.params, wrapped_uvk: w.wrapped_uvk });
		if (old) await pvault.deleteKeywrap(old.id);
	}

	// ---------- devices ----------

	async devices(): Promise<{ list: PvDevice[]; current?: string }> {
		const r = await pvault.devices();
		const meta = await deviceMeta(userId());
		const out: { list: PvDevice[]; current?: string } = { list: r.devices ?? [] };
		const cur = r.current_device_id ?? meta?.device_id;
		if (cur) out.current = cur;
		return out;
	}
	async revokeDevice(id: string): Promise<void> {
		await pvault.revokeDevice(id);
		const meta = await deviceMeta(userId());
		if (meta?.device_id === id) {
			await forgetDevice(userId());
			this.trusted = false;
		}
	}
	/** "Forget this device": delete the local device key. The vault stays open (the hub wrap opens it). */
	async forgetThisDevice(): Promise<void> {
		await forgetDevice(userId());
		this.trusted = false;
	}

	// ---------- close in this tab + private connector leases ----------

	/** Drops the keys held in this tab (sign-out, tests). There is no user-facing lock: the next refresh() reopens it. */
	async lock(): Promise<void> {
		this.pendingRecovery = '';
		this.dropKeys();
		if (this.status !== 'not_setup') this.status = 'locked';
		this.wizard = false;
	}

	/**
	 * Private connectors: a lease keeps the key in the hub's RAM for 15 minutes. While the vault is open in this tab the
	 * lease is renewed from the stored connector_dek, now and every 5 minutes.
	 */
	private startLeaseTimer() {
		void this.renewLeases();
		if (this.leaseTimer || typeof setInterval === 'undefined') return;
		this.leaseTimer = setInterval(() => void this.renewLeases(), 5 * 60 * 1000);
	}
	private stopLeaseTimer() {
		if (this.leaseTimer) clearInterval(this.leaseTimer);
		this.leaseTimer = null;
	}
	private async renewLeases() {
		if (this.status !== 'open') return;
		try {
			const { renewPrivateConnectors } = await import('./leases');
			await renewPrivateConnectors(this.items);
		} catch {
			/* best effort: the connector modal still unlocks by hand */
		}
	}
}

export const vault = new VaultStore();
