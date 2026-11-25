// Test hooks on window.__synusMock (mock mode only; used by the e2e tests): seed users, sessions,
// servers and keys, flip server readiness / installer / connector availability, and read back what
// the panel sent (respond and send bodies, opened envelopes, the "database").
import { mockNodeKeys, pubkeyFingerprint, sha256Hex } from '$lib/crypto/seal';
import { S, save, rid, emit } from './state';
import { authenticate, hashPassword } from './auth';
import { fingerprint, keyCache, keysFor, noKeyNodes, nodeOut, setInstallerStamped as setStamped } from './servers';
import { envelopeLog } from './secrets';
import { respondLog } from './tasks';
import { sendLog } from './threads';
import { setConnectorEnabled as setEnabled } from './connectors';
import { botMakesRoutine, routinesSnapshot } from './routines';
import { controlHooks } from './botControls';
import { gatewayBotHooks } from './gatewayBots';
import { templateHooks } from './templates';
import { defaultBot } from './bots';
import { seedHelpers } from './botRoster';
import type { SynusNode } from '../types';

export function installTestHooks() {
	if (typeof window !== 'undefined') {
		(window as unknown as { __synusMock: unknown }).__synusMock = {
			templates: templateHooks,
			gatewayBots: gatewayBotHooks,
			nodes: () => S.nodes.map((n) => ({ id: n.id, name: n.name, status: n.status, pubkey: n.pubkey })),
			/** the hub starts reporting a different public key for this node */
			async rotateNodeKey(nodeId: string) {
				const n = S.nodes.find((x) => x.id === nodeId);
				if (!n) throw new Error('no such node');
				const k = await mockNodeKeys(`rotated-${nodeId}-${Date.now()}`);
				keyCache.set(nodeId, k);
				n.pubkey = k.publicKeyB64;
				n.pubkey_fingerprint = await pubkeyFingerprint(k.publicKeyB64);
				save();
				emit(n.user_id, 'node_status', { node: nodeOut(n) });
			},
			setAdmin(email: string, flag: boolean) {
				const u = S.users.find((x) => x.email === email);
				if (!u) throw new Error('no such user');
				u.is_admin = flag;
				save();
			},
			async addUser(email: string, name: string) {
				S.users.push({
					id: rid('usr'),
					email,
					name,
					password_hash: await hashPassword('password-for-' + name),
					created_at: new Date().toISOString(),
					is_admin: false,
					suspended: false
				});
				save();
			},
			/** a second logged-in device for the current user */
			async addSession(userAgent: string) {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				const t = Date.now() - 3600_000;
				S.sessions.push({
					id: rid('ses'),
					user_id: a.user.id,
					token_hash: await sha256Hex(rid('othertoken')),
					created_at: t,
					last_seen_at: t,
					user_agent: userAgent
				});
				save();
			},
			/** the last opened envelope for a secret id, with the value redacted */
			openedEnvelope: (secretId: string) => envelopeLog[secretId] ?? null,
			/** shortcut for e2e: give the current user an online node, a model key and an agent name */
			async fastOnboard() {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				const uid = a.user.id;
				const id = rid('node');
				const k = await keysFor(id);
				S.nodes.push({
					id,
					user_id: uid,
					name: 'Fast VPS',
					host: '203.0.113.99',
					port: 22,
					status: 'online',
					host_fingerprint: fingerprint(),
					pubkey: k.publicKeyB64,
					pubkey_fingerprint: await pubkeyFingerprint(k.publicKeyB64),
					agent_version: '0.1.0',
					resources: null,
					last_seen: Date.now(),
					created_at: new Date().toISOString()
				});
				const now = new Date().toISOString();
				S.secrets.push({ id: rid('sec'), user_id: uid, kind: 'model', label: 'Seeded', meta: { provider: 'openai', default_model: 'gpt-4.1' }, nodes: [id], created_at: now, updated_at: now });
				S.agents[uid] = { name: 'Seed', avatar: { shape: 'orb', color: '#2f7bff' } };
				save();
			},
			/** add another online server (with resources) that holds the user's model keys */
			async addNode(name: string, cpuPct = 10) {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				const uid = a.user.id;
				const id = rid('node');
				const k = await keysFor(id);
				S.nodes.push({
					id, user_id: uid, name, host: `203.0.113.${10 + S.nodes.length}`, port: 22, status: 'online',
					host_fingerprint: fingerprint(), pubkey: k.publicKeyB64, pubkey_fingerprint: await pubkeyFingerprint(k.publicKeyB64),
					agent_version: '0.1.0', last_seen: Date.now(), created_at: new Date().toISOString(),
					resources: { cpu_pct: cpuPct, mem_used_mb: 800, mem_total_mb: 4096, disk_used_gb: 6, disk_total_gb: 80 }
				});
				for (const s of S.secrets) if (s.user_id === uid && s.kind === 'model') s.nodes.push(id);
				save();
				return id;
			},
			/** make a server not ready for runs (the hub then answers 409 no_server_ready): agent down, still installing, no model key */
			setNodeReadiness(nodeId: string, patch: { agent_ok?: boolean; install_phase?: string; no_model_key?: boolean }) {
				const n = S.nodes.find((x) => x.id === nodeId);
				if (!n) throw new Error('no such node');
				if (patch.agent_ok !== undefined) n.agent_ok = patch.agent_ok;
				if (patch.install_phase !== undefined) n.install_phase = patch.install_phase;
				if (patch.no_model_key !== undefined) patch.no_model_key ? noKeyNodes.add(nodeId) : noKeyNodes.delete(nodeId);
				save();
				emit(n.user_id, 'node_status', { node: nodeOut(n) });
			},
			/** the bodies the panel POSTed to /api/tasks/{id}/respond */
			responds: () => respondLog.slice(),
			sends: () => sendLog.slice(),
			setNodeStatus(nodeId: string, status: SynusNode['status']) {
				const n = S.nodes.find((x) => x.id === nodeId);
				if (!n) throw new Error('no such node');
				n.status = status;
				save();
				emit(n.user_id, 'node_status', { node: nodeOut(n) });
			},
			/** simulate a hub whose installer has not been stamped (SSH + one-command connect fail) */
			setInstallerStamped(v: boolean) {
				setStamped(v);
			},
			/** turn Google / GitHub sign-in on or off (the hub needs OAuth client credentials for it) */
			setConnectorEnabled(type: string, on: boolean) {
				setEnabled(type, on);
			},
			connectors: () => S.connectors.map((c) => ({ id: c.id, type: c.type, label: c.label, catalog_id: c.catalog_id })),
			files: () => S.files.map((f) => ({ id: f.id, name: f.name, size: f.size, thread_id: f.thread_id })),
			projects: () => S.projects.map((p) => ({ id: p.id, name: p.name, node_id: p.node_id, status: p.status })),
			/** add the six helper bots the channel / bot-message mocks use (Engineer @eng, Researcher, ...) */
			async seedHelperBots() {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				seedHelpers(a.user.id);
			},
			/** add bots with fixed ids (e.g. the memory mock's bot-ana / bot-ron) to the signed-in user */
			async seedBots(list: { id: string; name: string }[]) {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				const def = defaultBot(a.user.id);
				for (const [i, b] of list.entries()) {
					if (S.bots.some((x) => x.id === b.id)) continue;
					const handle = b.name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
					S.bots.push({ ...def, id: b.id, name: b.name, handle, label: '', instructions: '', is_default: false, dm_thread_id: null, sort: i + 1 });
				}
				save();
			},
			/** the default bot makes a (disabled) routine and posts the "Created routine" line in its DM */
			async botMakesRoutine(name?: string) {
				const a = await authenticate();
				if (!a) throw new Error('not logged in');
				const r = botMakesRoutine(a.user.id, name);
				return { routine_id: r.routine.id, thread_id: r.threadId };
			},
			routines: () => routinesSnapshot(),
			/** Phase 4: make POST /api/transcribe answer 400 with this message (null = work again) */
			setTranscribeFail: (message: string | null) => void (controlHooks.transcribeFail = message),
			/** Phase 4: make POST /api/transcribe answer 501, like a hub without it */
			setTranscribeMissing: (on: boolean) => void (controlHooks.transcribeMissing = on),
			/** Phase 4: make PUT /api/bots/{id}/connectors/{cid} fail with a 500 */
			setBotConnectorFail: (on: boolean) => void (controlHooks.connectorFail = on),
			/** Phase 4: size and type of the last audio blob sent to /api/transcribe */
			lastAudio: () => controlHooks.lastAudio,
			/** what the mock "database" holds for passwords/sessions (must be hashes) */
			dbDump: () => JSON.stringify({ users: S.users, sessions: S.sessions })
		};
	}
}
