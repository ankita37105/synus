// Private Vault session store. Keys live only in ./session (memory); this holds UI state and orchestrates
// unlock, handshake, items, sharing and the idle timer. Nothing secret is written to any web storage.
import { ApiError, errMessage } from '$lib/api/client';
import { accountSecurity, pvault, setVaultHooks, type PvDevice, type PvKeywrap, type PvNodeKey, type PvState } from '$lib/api/pvault';
import { app } from '$lib/state/app.svelte';
import { toast } from '$lib/state/toast.svelte';
import {
	createPasskeyWrap,
	buildRecoveryFrame,
	deriveKeys,
	zeroKeys,
	createPassphraseWrap,
	createRecoveryWrap,
	formatRecoveryCode,
	newRecoveryRaw,
	newUvk,
	parseRecoveryCode,
	sealUvkToNode,
	stepupSig,
	unwrapPasskey,
	unwrapPassphrase,
	unwrapRecovery,
	vaultFingerprint,
	VaultError,
	zero,
	type Keywrap
} from './crypto';
import { b64d, b64e, utf8 } from './encoding';
import { createDevice, forgetDevice, hasDevice, loadDeviceUvk, saveDeviceWrap, signWithDevice, deviceMeta } from './device';
import { runHandshake } from './handshake';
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

export const IDLE_KEY = 'synus.vault.idle_s';
export const IDLE_CHOICES = [300, 900, 1800, 3600];
const DEFAULT_IDLE = 900;

function loadIdle(): number {
	try {
		const n = Number(localStorage.getItem(IDLE_KEY));
		return IDLE_CHOICES.includes(n) ? n : DEFAULT_IDLE;
	} catch {
		return DEFAULT_IDLE;
	}
}

const nowS = () => Math.floor(Date.now() / 1000);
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
	idleSeconds = $state(loadIdle());
	nodeInfo = $state<NodeVaultInfo[]>([]);
	/** the last re-verification context: why the screen is showing */
	lockReason = $state('');
	sharing = $state(false);
	/** setup wizard progress (memory only, so the recovery code can be shown again if the panel re-renders) */
	wizardStep = $state<'recovery' | 'passkey' | 'servers'>('recovery');
	pendingRecovery = $state('');
	/** result of the emailed "cancel recovery" link, shown as a banner on the vault settings */
	cancelBanner = $state<{ kind: 'ok' | 'err'; text: string } | null>(null);
	private cancelRan = false;

	private timer: ReturnType<typeof setInterval> | null = null;
	private lastActivity = Date.now();
	private handlersOn = false;
	private openingPromise: Promise<void> | null = null;

	constructor() {
		setVaultHooks({
			onLocked: () => this.markReverify('hub'),
			reopen: () => this.silentReopen()
		});
	}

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
				this.status = 'not_setup';
				return;
			}
			this.trusted = await hasDevice(userId());
			if (hub.lock_state === 'reverify') {
				this.markReverify('hub');
				return;
			}
			if (hasRing() && (hub.open_until ?? 0) > nowS()) {
				this.status = 'open';
				this.openUntil = hub.open_until ?? 0;
				return;
			}
			if (hasRing()) void this.lock(false);
			this.status = 'locked';
		} catch (e) {
			this.error = errMessage(e);
			if (this.status === 'loading') this.status = 'error';
		}
	}

	private markReverify(reason: string) {
		this.lockReason = reason;
		this.dropKeys();
		this.status = 'reverify';
	}

	private dropKeys() {
		clearRing();
		this.items = [];
		this.broken = [];
		this.stopTimer();
	}

	// ---------- opening ----------

	/** Silent device-key handshake. UVK comes from the local device wrap (never from the hub). */
	async openTrusted(): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			const uvk = await loadDeviceUvk(uid);
			if (!uvk) throw new VaultError('no_device_wrap', 'This browser does not have a saved key. Use your passphrase instead.');
			try {
				await this.handshake();
				await this.finishOpen(uvk);
			} catch (e) {
				clearRing();
				zero(uvk);
				throw e;
			}
		});
	}

	/** Runs the handshake with this browser's device key. */
	async handshake(): Promise<void> {
		const uid = userId();
		const meta = await deviceMeta(uid);
		if (!meta) throw new VaultError('no_device', 'This browser is not registered yet.');
		try {
			const r = await runHandshake(meta.device_id, {
				origin: location.origin,
				userId: uid,
				begin: (id) => pvault.handshakeBegin(id),
				complete: (b) => pvault.handshakeComplete(b),
				sign: (data) => signWithDevice(uid, data),
				passkey: async (req, challenge) => {
					const rq = req as { allowCredentials?: unknown[] } | null;
					return assertPasskey(rq, challenge);
				}
			});
			this.openUntil = r.open_until;
		} catch (e) {
			if (e instanceof ApiError && e.status === 423) this.markReverify('handshake');
			throw e;
		}
	}

	/** Used by the API layer on 403 vault_closed and by the 60 second renewal timer. */
	async silentReopen(): Promise<boolean> {
		if (!hasRing() || !this.trusted) return false;
		try {
			await this.handshake();
			return true;
		} catch {
			return false;
		}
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
		// make sure this browser keeps a local wrap so the next open is silent
		if (this.trusted) await saveDeviceWrap(uid, uvk).catch(() => {});
		const { items, broken } = await loadItems();
		this.items = items;
		this.broken = broken;
		this.status = 'open';
		this.touch();
		this.startTimer();
		void this.afterOpen();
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

	/** Passphrase unlock on a trusted browser: handshake first (no UVK needed), then unwrap the passphrase wrap. */
	async openWithPassphrase(passphrase: string): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			if (!(await hasDevice(uid))) throw new VaultError('not_trusted', 'This browser is new to your vault. Verify it first.');
			await this.handshake();
			const uvk = await this.unwrapFromHub((w) => (w.kind === 'passphrase' ? unwrapPassphrase(uid, w as Keywrap, passphrase) : null));
			await this.finishOpen(uvk);
		});
	}
	async openWithRecoveryCode(code: string): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			if (!(await hasDevice(uid))) throw new VaultError('not_trusted', 'This browser is new to your vault. Verify it first.');
			const raw = parseRecoveryCode(code);
			await this.handshake();
			const uvk = await this.unwrapFromHub((w) => (w.kind === 'recovery' ? unwrapRecovery(uid, w as Keywrap, raw) : null));
			await this.finishOpen(uvk);
		});
	}
	async openWithPasskey(): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			if (!(await hasDevice(uid))) throw new VaultError('not_trusted', 'This browser is new to your vault. Verify it first.');
			await this.handshake();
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

	// ---------- new browser (enrolment) ----------

	/** Send the second proof for a NEW browser (or for a locked account). */
	async sendProof(purpose: 'reverify' | 'enroll', method: 'email' | 'totp'): Promise<void> {
		await pvault.reverifySend(purpose, method);
	}
	async verifyProof(
		purpose: 'reverify' | 'enroll',
		codes: { email_code?: string; totp_code?: string; backup_code?: string; stepup_sig?: string }
	): Promise<void> {
		const r = await pvault.reverifyVerify({ purpose, ...codes });
		if (purpose === 'reverify') {
			this.lockReason = '';
			await this.refresh();
			if (this.status === 'reverify' && r.lock_state === 'ok') this.status = 'locked';
		}
	}

	/** After an enroll proof: unwrap the UVK with what the user knows, register this browser, handshake, open. */
	async enrollWith(how: { passphrase?: string; recoveryCode?: string; passkey?: boolean }): Promise<void> {
		return this.guardOpen(async () => {
			const uid = userId();
			await loadSodium();
			let uvk: Uint8Array;
			if (how.passkey) uvk = await this.unwrapPasskeyFromHub(uid);
			else if (how.recoveryCode) {
				const raw = parseRecoveryCode(how.recoveryCode);
				uvk = await this.unwrapFromHub((w) => (w.kind === 'recovery' ? unwrapRecovery(uid, w as Keywrap, raw) : null));
			} else {
				const pw = how.passphrase ?? '';
				uvk = await this.unwrapFromHub((w) => (w.kind === 'passphrase' ? unwrapPassphrase(uid, w as Keywrap, pw) : null));
			}
			try {
				const dev = await createDevice(uid);
				await pvault.addDevice({ id: dev.device_id, name: describeDevice(), pub_spki: dev.pub_spki });
				this.trusted = true;
				await saveDeviceWrap(uid, uvk);
				await this.handshake();
				await this.finishOpen(uvk);
			} catch (e) {
				zero(uvk);
				if (!hasRing()) {
					await forgetDevice(uid);
					this.trusted = false;
				}
				throw e;
			}
		});
	}

	/** Stepup (account without verified email or 2FA): prove knowledge of the passphrase/recovery code. */
	async stepupVerify(purpose: 'reverify' | 'enroll', how: { passphrase?: string; recoveryCode?: string }): Promise<void> {
		const uid = userId();
		await loadSodium();
		const wraps = await pvault.keywraps().catch((e) => {
			if (e instanceof ApiError && (e.status === 403 || e.status === 423))
				throw new VaultError('stepup_unavailable', 'This account has no verified email or authenticator, so a new browser cannot be added from here. Open the vault in a browser you already trust and add one in Security.');
			throw e;
		});
		let uvk: Uint8Array;
		if (how.recoveryCode) {
			const raw = parseRecoveryCode(how.recoveryCode);
			const w = wraps.find((x) => x.kind === 'recovery');
			if (!w) throw new VaultError('no_wrap', 'No recovery code is set up.');
			uvk = unwrapRecovery(uid, w as Keywrap, raw);
		} else {
			const w = wraps.find((x) => x.kind === 'passphrase');
			if (!w) throw new VaultError('no_wrap', 'No passphrase is set up.');
			uvk = await unwrapPassphrase(uid, w as Keywrap, how.passphrase ?? '');
		}
		const keys = deriveKeys(uvk);
		try {
			const { nonce } = await pvault.reverifySend(purpose, 'stepup');
			if (!nonce) throw new VaultError('stepup_unavailable', 'The server did not send a challenge.');
			await this.verifyProof(purpose, { stepup_sig: stepupSig(nonce, keys.signSecret) });
		} finally {
			zeroKeys(keys);
			zero(uvk);
		}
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
			// recovery code: shown once, only the wrap is stored
			const raw = newRecoveryRaw();
			const rw = createRecoveryWrap(uid, uvk, raw);
			await pvault.addKeywrap({ id: rw.id, kind: rw.kind, params: rw.params, wrapped_uvk: rw.wrapped_uvk });
			const code = formatRecoveryCode(raw);
			zero(raw);
			this.wizard = true;
			this.wizardStep = 'recovery';
			this.pendingRecovery = code;
			this.openUntil = nowS() + 600;
			this.status = 'open';
			this.items = [];
			this.touch();
			this.startTimer();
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
		this.touch();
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
		this.touch();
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
			await this.lock(false);
			await this.refresh();
		}
	}
	/** "Forget this device": delete local keys. The vault locks and this browser must be verified again. */
	async forgetThisDevice(): Promise<void> {
		await forgetDevice(userId());
		this.trusted = false;
		await this.lock(true);
	}

	// ---------- lock + idle ----------

	async lock(tellHub = true): Promise<void> {
		const wasOpen = this.status === 'open';
		this.pendingRecovery = '';
		this.dropKeys();
		if (this.status !== 'reverify' && this.status !== 'not_setup') this.status = 'locked';
		this.wizard = false;
		if (tellHub && wasOpen) await pvault.lock().catch(() => {});
	}

	setIdle(seconds: number) {
		if (!IDLE_CHOICES.includes(seconds)) return;
		this.idleSeconds = seconds;
		try {
			localStorage.setItem(IDLE_KEY, String(seconds));
		} catch {
			/* not persisted */
		}
	}

	touch() {
		this.lastActivity = Date.now();
	}

	private onActivity = () => {
		this.lastActivity = Date.now();
	};

	private startTimer() {
		if (typeof window === 'undefined') return;
		if (!this.handlersOn) {
			for (const ev of ['pointerdown', 'keydown', 'wheel', 'touchstart']) window.addEventListener(ev, this.onActivity, { passive: true });
			this.handlersOn = true;
		}
		if (this.timer) return;
		this.timer = setInterval(() => void this.tick(), 5000);
	}
	private stopTimer() {
		if (this.timer) clearInterval(this.timer);
		this.timer = null;
		if (this.handlersOn && typeof window !== 'undefined') {
			for (const ev of ['pointerdown', 'keydown', 'wheel', 'touchstart']) window.removeEventListener(ev, this.onActivity);
			this.handlersOn = false;
		}
	}
	private async tick() {
		if (this.status !== 'open' || this.wizard) return;
		if (Date.now() - this.lastActivity > this.idleSeconds * 1000) {
			await this.lock(true);
			toast.info('Vault locked after a period of inactivity.');
			return;
		}
		// the 10 minute window is fixed: renew silently while the tab is in use and has <60 s left
		if (this.openUntil - nowS() < 60 && typeof document !== 'undefined' && document.visibilityState === 'visible') {
			if (!(await this.silentReopen())) this.openUntil = 0;
		}
	}
}

export const vault = new VaultStore();
