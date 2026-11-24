// Mock servers (nodes) core: SSH connect with host-key confirm, one-command join tokens, the
// scripted install progress, agent update and delete; the node keys that open sealed secrets;
// how a node is sent (with capacity) and the readiness / "auto" server choice used by chat sends.
// retry-install / repair / logs / restart live in ./nodes.ts (wired in ./submocks.ts).
import { mockNodeKeys, pubkeyFingerprint } from '$lib/crypto/seal';
import { S, save, sleep, rid, emit, json, fail, strip, mine, node, type Owned } from './state';
import { route } from './router';
import type { NodeStatusPayload, SynusNode } from '../types';

export function fingerprint(): string {
	const a = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
	let s = '';
	for (let i = 0; i < 43; i++) s += a[Math.floor(Math.random() * a.length)];
	return `SHA256:${s}`;
}

// ---- node keys ----
export const keyCache = new Map<string, Awaited<ReturnType<typeof mockNodeKeys>>>();
export async function keysFor(nodeId: string) {
	let k = keyCache.get(nodeId);
	if (!k) {
		k = await mockNodeKeys(`mock-node-${nodeId}`);
		keyCache.set(nodeId, k);
	}
	return k;
}

async function runInstall(nodeId: string, uid: string, fromPhase: number) {
	const phases: [NonNullable<NodeStatusPayload['phase']>, string[]][] = [
		['connecting', ['Connecting over SSH', 'Host key verified', 'Detected Ubuntu 24.04 (x86_64)']],
		[
			'installing_deps',
			['apt-get update', 'Installing python3, git, ripgrep, ffmpeg', 'Installing node 22 and uv']
		],
		[
			'installing_agent',
			['Downloading agent bundle 0.1.0', 'Verifying checksum (sha256 ok)', 'Creating user "synus"']
		],
		['starting', ['Generating server key pair (stays on this machine)', 'Starting synus-agent.service']]
	];
	const node = () => S.nodes.find((n) => n.id === nodeId);
	for (let p = fromPhase; p < phases.length; p++) {
		const [phase, lines] = phases[p] as (typeof phases)[number];
		for (const line of lines) {
			await sleep(650);
			if (!node()) return;
			emit(uid, 'node_status', { node: nodeId, phase, log_line: line });
		}
	}
	await sleep(700);
	const n = node();
	if (!n) return;
	const k = await keysFor(nodeId);
	const fp = await pubkeyFingerprint(k.publicKeyB64);
	Object.assign(n, {
		status: 'online',
		pubkey: k.publicKeyB64,
		pubkey_fingerprint: fp,
		agent_version: '0.1.0',
		last_seen: Date.now(),
		resources: {
			cpu_pct: 4 + Math.round(Math.random() * 10),
			mem_used_mb: 520 + Math.round(Math.random() * 300),
			mem_total_mb: 4096,
			disk_used_gb: 6.4,
			disk_total_gb: 80
		}
	});
	if (!S.schedules.some((s) => s.user_id === uid)) {
		S.schedules.push(
			{
				id: rid('sch'),
				user_id: uid,
				node_id: nodeId,
				name: 'Nightly backup of ~/synus/projects',
				cron: '0 2 * * *',
				enabled: true,
				next_run: Date.now() + 5 * 3600_000,
				last_status: null
			},
			{
				id: rid('sch'),
				user_id: uid,
				node_id: nodeId,
				name: 'Weekly dependency update check',
				cron: '0 9 * * 1',
				enabled: false,
				next_run: null,
				last_status: 'ok'
			}
		);
	}
	save();
	emit(uid, 'node_status', { node: nodeOut(n), phase: 'done', log_line: 'Synus agent is online' });
}

export const OPEN = ['running', 'waiting'];
/** a node as the hub sends it: online servers report how busy they are (contract 6.1) */
export function nodeOut(n: Owned<SynusNode>): SynusNode {
	const out = strip(n) as SynusNode;
	if (n.status !== 'online') return out;
	const on = S.tasks.filter((t) => t.node_id === n.id);
	const running = on.filter((t) => OPEN.includes(t.status)).length;
	return {
		...out,
		capacity: { max_runs: 4, running: Math.min(4, running), queued: on.filter((t) => t.status === 'queued').length, max_helpers: 16, helpers_running: 0 }
	};
}
/** servers the test hook marked as missing a model key (no_server_ready reason no_model_key) */
export const noKeyNodes = new Set<string>();
/** why a server cannot take a run right now (null = ready): the reasons of the hub's no_server_ready */
export function nodeNotReady(n: SynusNode): 'offline' | 'installing' | 'updating' | 'agent_down' | 'error' | 'no_model_key' | null {
	if (n.status === 'installing' || n.status === 'pending_host_confirm') return 'installing';
	if (n.status === 'updating') return 'updating';
	if (n.status === 'error') return 'error';
	if (n.status !== 'online') return 'offline';
	if (n.install_phase && n.install_phase !== 'done') return 'installing';
	if (n.agent_ok === false) return 'agent_down';
	if (noKeyNodes.has(n.id)) return 'no_model_key';
	return null;
}
/** the hub's "auto" choice: online, has an acked model key, enough disk/memory, lowest load score */
export function bestNode(uid: string): Owned<SynusNode> | undefined {
	let best: { n: Owned<SynusNode>; score: number } | undefined;
	for (const n of mine(S.nodes, uid)) {
		if (n.status !== 'online') continue;
		if (!S.secrets.some((s) => s.user_id === uid && s.kind === 'model' && s.nodes.includes(n.id))) continue;
		const r = n.resources;
		const memPct = r && r.mem_total_mb ? (r.mem_used_mb / r.mem_total_mb) * 100 : 0;
		if (r && (r.disk_total_gb - r.disk_used_gb < 2 || memPct > 90)) continue;
		const running = S.tasks.filter((x) => x.node_id === n.id && OPEN.includes(x.status)).length;
		const score = running * 30 + (r?.cpu_pct ?? 0) * 0.5 + memPct * 0.5;
		if (!best || score < best.score) best = { n, score };
	}
	return best?.n;
}

// Test hook: simulate a hub whose installer has not been stamped yet.
let installerStamped = true;
export const setInstallerStamped = (v: boolean) => {
	installerStamped = v;
};

/** GET/POST /api/nodes, join-token, confirm-host, update, DELETE */
export function registerServerRoutes() {
	route('GET', '/api/nodes', true, ({ uid }) => json(200, { nodes: mine(S.nodes, uid).map(nodeOut) }));
	route('POST', '/api/nodes', true, async ({ uid, body }) => {
		if (!installerStamped) return fail(503, 'installer_not_stamped', 'installer is not available');
		const { name, host, port, username, auth } = body;
		if (!name || !host || !username) return fail(400, 'invalid_request', 'Name, host and username are required.');
		if (auth?.type === 'password' && !auth.password) return fail(400, 'invalid_request', 'Enter the SSH password.');
		if (auth?.type === 'key' && !String(auth.private_key ?? '').includes('PRIVATE KEY')) return fail(400, 'invalid_key', 'That does not look like a private key (expected a PEM block).');
		if (/^(10\.|192\.168\.|127\.|localhost)/.test(String(host))) return fail(422, 'host_not_allowed', 'Private and local addresses cannot be used. Use your VPS public IP or hostname.');
		if (String(host).startsWith('bad')) return fail(502, 'connect_failed', `Couldn't connect to ${host}:${port}. Check the address and that SSH is running.`);
		await sleep(900);
		const n: Owned<SynusNode> = {
			id: rid('node'),
			user_id: uid,
			name: String(name),
			host: String(host),
			port: Number(port) || 22,
			status: 'pending_host_confirm',
			host_fingerprint: fingerprint(),
			pubkey: '',
			pubkey_fingerprint: '',
			agent_version: '',
			resources: null,
			last_seen: null,
			created_at: new Date().toISOString()
		};
		S.nodes.push(n);
		save();
		return json(202, { node: nodeOut(n) });
	});
	route('POST', '/api/nodes/join-token', true, ({ uid, body }) => {
		if (!installerStamped) return fail(503, 'installer_not_stamped', 'installer is not available');
		const name = String(body.name ?? '').trim();
		if (!name) return fail(400, 'invalid_request', 'Give this server a name.');
		const n: Owned<SynusNode> = {
			id: rid('node'),
			user_id: uid,
			name,
			host: '',
			port: 22,
			status: 'installing',
			host_fingerprint: '',
			pubkey: '',
			pubkey_fingerprint: '',
			agent_version: '',
			resources: null,
			last_seen: null,
			created_at: new Date().toISOString()
		};
		S.nodes.push(n);
		const jt = `jt_${rid('a')}${rid('b')}`;
		save();
		// pretend the user ran the command a few seconds later
		setTimeout(() => void runInstall(n.id, uid, 1), 6000);
		return json(200, {
			node: nodeOut(n),
			join_token: jt,
			command: `curl -fsSL ${location.origin}/install.sh | sudo bash -s -- ${jt}`
		});
	});
	route('POST', '/api/nodes/([^/]+)/confirm-host', true, ({ uid, body, m }) => {
		const n = node(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		if (n.status !== 'pending_host_confirm') return fail(409, 'bad_state', 'This server is not waiting for confirmation.');
		if (body.fingerprint !== n.host_fingerprint) return fail(400, 'fingerprint_mismatch', 'The fingerprint does not match the one the server presented.');
		n.status = 'installing';
		save();
		void runInstall(n.id, uid, 0);
		return json(202, { node: nodeOut(n) });
	});
	route('POST', '/api/nodes/([^/]+)/update', true, ({ uid, m }) => {
		const n = node(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		n.status = 'updating';
		emit(uid, 'node_status', { node: nodeOut(n) });
		setTimeout(() => {
			n.status = 'online';
			n.agent_version = '0.1.1';
			emit(uid, 'node_status', { node: nodeOut(n), phase: 'done' });
		}, 2500);
		return json(202);
	});
	route('DELETE', '/api/nodes/([^/]+)', true, ({ uid, m }) => {
		const n = node(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		S.nodes = S.nodes.filter((x) => x !== n);
		delete S.nodeAgents[n.id];
		for (const s of S.secrets) s.nodes = s.nodes.filter((id) => id !== n.id);
		save();
		return json(204);
	});
}
