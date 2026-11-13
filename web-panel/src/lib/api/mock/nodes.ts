// Mock (VITE_MOCK=1) for the server endpoints used by the connect flow and the server detail
// page: retry-install, repair, logs, restart, PATCH accept_delegations. mock.ts registers it in
// its normal router with its real node state:
//
//     registerNodesMock({ route, getNode, patchNode, progress, json, fail })
//
// Test hooks: window.__synusMockNodes (see the bottom of this file).
import type { SynusNode } from '../types';

type NodeX = SynusNode;
type Body = Record<string, any>;
type Handler = (a: { uid: string; body: Body; m: RegExpMatchArray }) => Promise<Response> | Response;
export interface NodesMockCtx {
	/** register an authenticated route (path is a regex source, anchored) */
	route(method: string, path: string, h: Handler): void;
	getNode(uid: string, id: string): Promise<NodeX | undefined>;
	/** merge fields into the stored node, persist, and emit node_status {node} */
	patchNode(uid: string, id: string, fields: Partial<NodeX>): Promise<void>;
	/** emit node_status {node: id, phase?, log_line?} */
	progress(uid: string, id: string, phase?: string, line?: string): void;
	json(status: number, body?: unknown): Response;
	fail(status: number, code: string, message: string): Response;
}

const sleep = (n: number) => new Promise<void>((r) => setTimeout(r, n));

/** what the next mock install does: succeed, or stop with this error at this phase */
let nextFailure: { error: string; phase: string; tail: string } | null = null;
let restarts = 0;
let logsUnsupported = false;
/** install runs in flight, by node id (a new run cancels the old one) */
const runs = new Map<string, number>();
let lastBody: Body | null = null;

const SCRIPT: [string, string[]][] = [
	['connecting', ['Connected over SSH (host key matches the one you trusted)', 'Detected Ubuntu 24.04 (x86_64), 2 GB RAM']],
	['installing_deps', ['apt-get update', 'Installing python3, git, ripgrep, ffmpeg']],
	['installing_agent', ['Downloading agent bundle', 'Verifying checksum (sha256 ok)']],
	['starting', ['Starting synus-agent.service', 'Starting synus-link.service']],
	['connecting_hub', ['Waiting for synus-link to connect to Synus', 'synus-link connected']]
];

async function runInstall(ctx: NodesMockCtx, uid: string, id: string, opts: SynusNode['install_opts']) {
	const run = (runs.get(id) ?? 0) + 1;
	runs.set(id, run);
	const fail = nextFailure;
	nextFailure = null;
	const tail: string[] = [];
	for (const [phase, lines] of SCRIPT) {
		for (const line of lines) {
			await sleep(350);
			if (runs.get(id) !== run || !(await ctx.getNode(uid, id))) return;
			tail.push(`[synus-install] ${line}`);
			ctx.progress(uid, id, phase, line);
		}
		await ctx.patchNode(uid, id, { install_phase: phase });
		if (fail && fail.phase === phase) {
			const [code, ...rest] = fail.error.split(': ');
			ctx.progress(uid, id, undefined, `ERROR ${rest.join(': ') || code}`);
			await ctx.patchNode(uid, id, {
				status: 'error',
				install_error: fail.error,
				install_log_tail: [...tail, fail.tail || `[synus-install] SYNUS_ERROR ${code} ${rest.join(': ')}`].join('\n')
			});
			return;
		}
	}
	await sleep(300);
	if (runs.get(id) !== run) return;
	await ctx.patchNode(uid, id, {
		status: 'online',
		install_phase: 'done',
		install_error: '',
		install_log_tail: tail.join('\n'),
		agent_ok: true,
		link_version: '0.3.3+mock',
		os: 'ubuntu 24.04',
		arch: 'amd64',
		caps: ['steer', 'files', 'agent_api', 'agent_config', 'diagnostics'],
		...(opts ? { install_opts: opts } : {}),
		last_seen: Date.now()
	});
	ctx.progress(uid, id, 'done', 'Synus agent is online');
}

const LOGS = {
	agent: [
		'Nov 12 09:14:02 vps synus-agent[812]: api_server listening on 127.0.0.1:8650',
		'Nov 12 09:14:03 vps synus-agent[812]: loaded 299 skills, 14 toolsets',
		'Nov 12 09:20:41 vps synus-agent[812]: run task_9f2 finished in 41.2s',
		'Nov 12 09:21:00 vps synus-agent[812]: OPENAI_API_KEY=[redacted]'
	],
	link: [
		'Nov 12 09:13:58 vps synus-link[640]: connected to hub (protocol 3)',
		'Nov 12 09:14:04 vps synus-link[640]: agent healthy (/health/detailed ok)',
		'Nov 12 09:30:00 vps synus-link[640]: resources cpu=6% mem=812/2048MB'
	],
	apply: ['Nov 12 09:13:40 vps synus-apply[512]: swapped synus-link to 0.3.3+mock']
};

export function registerNodesMock(ctx: NodesMockCtx) {
	const { route, json, fail } = ctx;
	const creds = (b: Body) => {
		const a = b.auth as Body | undefined;
		if (!a || (a.type === 'password' ? !a.password : !String(a.private_key ?? '').includes('PRIVATE KEY')))
			return fail(400, 'credentials_required', 'Enter the SSH password or private key again. Synus never stores them.');
		if (a.sudo_password === 'wrong-sudo')
			return fail(400, 'sudo_password_rejected', 'sudo rejected that password. Check the sudo password for this user.');
		return null;
	};

	const retry = (kind: 'retry' | 'repair'): Handler => async ({ uid, body, m }) => {
		lastBody = redact(body);
		const n = await ctx.getNode(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		if (n.status === 'installing') return fail(409, 'install_running', 'An install is already running on this server.');
		const opts = (body.install_opts ?? n.install_opts) as SynusNode['install_opts'];
		if (!n.host) {
			if (kind === 'repair') return fail(409, 'no_ssh', 'This server joined with the install command. Run a new command instead.');
			await ctx.patchNode(uid, n.id, { status: 'installing', install_error: '', install_phase: '' });
			const jt = `jt_${Math.random().toString(36).slice(2, 12)}`;
			setTimeout(() => void runInstall(ctx, uid, n.id, opts), 2500);
			return json(200, {
				node: { ...n, status: 'installing', install_error: '' },
				join_token: jt,
				command: `curl -fsSL --proto '=https' ${location.origin}/install.sh | SYNUS_JOIN_TOKEN=${jt} $( [ "$(id -u)" = 0 ] || echo sudo ) --preserve-env=SYNUS_JOIN_TOKEN bash -s -- --hub ${location.origin}`
			});
		}
		const bad = creds(body);
		if (bad) return bad;
		await ctx.patchNode(uid, n.id, { status: 'installing', install_error: '', install_phase: '' });
		void runInstall(ctx, uid, n.id, opts);
		return json(202, { node: { ...n, status: 'installing', install_error: '' } });
	};
	route('POST', '/api/nodes/([^/]+)/retry-install', retry('retry'));
	route('POST', '/api/nodes/([^/]+)/repair', retry('repair'));

	route('GET', '/api/nodes/([^/]+)/logs', async ({ uid, m }) => {
		const n = await ctx.getNode(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		if (n.status !== 'online') return fail(409, 'node_offline', `${n.name} is not connected right now.`);
		if (logsUnsupported) return fail(501, 'not_implemented', 'This server’s link does not support diagnostics.');
		await sleep(250);
		return json(200, {
			collected_at: Math.floor(Date.now() / 1000),
			logs: { agent: LOGS.agent.join('\n'), link: LOGS.link.join('\n'), apply: LOGS.apply.join('\n') },
			versions: { agent: n.agent_version || '0.1.0', link: n.link_version || '0.3.3+mock', hermes: '0.9.2' },
			agent_ok: n.agent_ok !== false,
			disk: { used_gb: 6.4, total_gb: 80 },
			mem: { used_mb: 812, total_mb: 2048 }
		});
	});

	route('PATCH', '/api/nodes/([^/]+)', async ({ uid, m, body }) => {
		const n = await ctx.getNode(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		const hasToggle = typeof body.accept_delegations === 'boolean';
		const hasFleet = Array.isArray(body.tags) || typeof body.role === 'string';
		if (!hasToggle && !hasFleet) return fail(400, 'invalid_request', 'accept_delegations, tags or role is required.');
		const patch: Partial<NodeX> = {};
		if (hasToggle) patch.install_opts = { ...(n.install_opts ?? {}), no_delegations: !body.accept_delegations || undefined } as NodeX['install_opts'];
		if (Array.isArray(body.tags)) {
			const tags = (body.tags as unknown[]).map((t) => String(t).trim().toLowerCase()).filter(Boolean);
			if (tags.some((t) => !/^[a-z0-9][a-z0-9_.-]{0,31}$/.test(t))) return fail(400, 'invalid_request', 'Tags are one short word each.');
			patch.tags = [...new Set(tags)].sort();
		}
		if (typeof body.role === 'string') patch.role = body.role.trim().toLowerCase() || undefined;
		await ctx.patchNode(uid, n.id, patch);
		return json(200, { node: { ...n, ...patch } });
	});

	route('POST', '/api/nodes/([^/]+)/restart', async ({ uid, m }) => {
		const n = await ctx.getNode(uid, m[1] as string);
		if (!n) return fail(404, 'not_found', 'Server not found.');
		if (n.status !== 'online') return fail(409, 'node_offline', `${n.name} is not connected right now.`);
		restarts++;
		await ctx.patchNode(uid, n.id, { agent_ok: false });
		setTimeout(() => void ctx.patchNode(uid, n.id, { agent_ok: true }), 1200);
		return json(200, { ok: true });
	});

	if (typeof window !== 'undefined') {
		(window as unknown as { __synusMockNodes: unknown }).__synusMockNodes = {
			/** the node's install stopped with this error ("<code>: <message>") */
			async failInstall(id: string, error: string, tail = '', phase = 'installing_deps') {
				await ctx.patchNode('', id, {
					status: 'error',
					install_phase: phase,
					install_error: error,
					install_log_tail: tail || `[synus-install] apt-get update\n[synus-install] SYNUS_ERROR ${error.replace(': ', ' ')}`
				});
			},
			/** the next mock install run stops with this error at this phase */
			failNextInstall(error: string, phase = 'installing_deps', tail = '') {
				nextFailure = { error, phase, tail };
			},
			async setFields(id: string, fields: Partial<NodeX>) {
				await ctx.patchNode('', id, fields);
			},
			setLogsUnsupported(v: boolean) {
				logsUnsupported = v;
			},
			restarts: () => restarts,
			/** the last retry/repair body, credentials redacted */
			lastBody: () => lastBody
		};
	}
}

function redact(b: Body): Body {
	const a = b.auth as Body | undefined;
	if (!a) return { ...b };
	const out: Body = { ...a };
	for (const k of ['password', 'private_key', 'passphrase', 'sudo_password']) if (out[k]) out[k] = '[set]';
	return { ...b, auth: out };
}

