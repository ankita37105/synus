// Which models can run where, and which node_id to send. Shared by the composer and "Retry".
//
// - A key stored on Synus ("hub") runs in the Synus cloud (node_id "cloud"), or on a server whose caps
//   include "hub_llm" (the server calls the hub's model proxy; the key never leaves Synus).
// - A key locked to a server ("node") runs on a server that holds it: node_id "auto" or that server.
// - A project pinned to a server can only use that server's keys.
// - "Auto model" (model "auto", no key) lets the hub pick the best model for each task (and a roster
//   for helpers) from every key the run can use: keys stored on Synus and keys stored on the server.
//   It is offered whenever such a key exists: in the cloud a Synus key; on a chosen/pinned server a
//   key stored on that server, or a Synus key when the server can use the hub's model proxy (caps
//   "hub_llm"); with server "Auto" a Synus key or an online server holding its own key. On a server
//   chat Auto keeps the server (node_id stays that server); with server "Auto" it stays "auto" while
//   an online server can run it, else it runs in the cloud. It is the default when nothing was chosen
//   yet and a Synus key would be used anyway.
import type { HubModel, ModelMeta, Secret, SynusNode } from '$lib/api/types';

export interface RunInput {
	models: HubModel[];
	secrets: Secret[];
	nodes: SynusNode[];
	/** the project's server, when it has one */
	pinnedNodeId?: string | null;
	/** the server this chat already runs on (an existing server chat stays on it); not "cloud" */
	threadNodeId?: string | null;
	/** "auto", "cloud" or a server id */
	serverPref: string;
	secretId: string;
	model: string;
}
export interface RunTarget {
	usable: HubModel[];
	selected: HubModel | undefined;
	/** value for node_id when sending ("auto" | "cloud" | server id) */
	nodeId: string;
	/** the explicitly chosen server (not a pinned project server) */
	chosenNode: SynusNode | undefined;
	/** the server this chat is locked to (its project's or the one it ran on) */
	pinnedNode: SynusNode | undefined;
	/** "Auto model" is the current choice (send model "auto" with no key) */
	auto: boolean;
	/** "Auto model" can be offered here (a Synus key or a key on the server can run) */
	autoAvailable: boolean;
	/** what to send: the key id ("" for Auto) and the model name ("auto" for Auto) */
	secretId: string;
	model: string;
}

export const AUTO_MODEL = 'auto';
export const isAutoModel = (m: { model: string } | string | undefined | null): boolean =>
	(typeof m === 'string' ? m : m?.model) === AUTO_MODEL;

/** Older hubs have no /api/models: build the same list from the secrets. */
export function modelsFromSecrets(secrets: Secret[]): HubModel[] {
	const out: HubModel[] = [];
	for (const s of secrets) {
		if (s.kind !== 'model') continue;
		const m = s.meta as ModelMeta;
		out.push({
			secret_id: s.id,
			provider: m.provider,
			model: m.default_model ?? '',
			label: s.label,
			storage: m.storage === 'hub' ? 'hub' : 'node'
		});
	}
	return out;
}

/** the server can run Synus keys (and Auto) through the hub's model proxy */
export const canUseHubModels = (n: Pick<SynusNode, 'caps'> | undefined | null): boolean => !!n?.caps?.includes('hub_llm');

export function resolveRun(i: RunInput): RunTarget {
	// the hub may list a virtual "auto" entry; the composer shows its own pinned row for it
	const real = i.models.filter((m) => !isAutoModel(m));
	const base = real.length ? real : modelsFromSecrets(i.secrets);
	const projectPin = i.pinnedNodeId ? i.nodes.find((n) => n.id === i.pinnedNodeId) : undefined;
	// a chat that ran on a server stays on it (locked chip); the cloud is never remembered on a chat
	const threadPin =
		i.threadNodeId && i.threadNodeId !== 'cloud' && i.threadNodeId !== 'auto'
			? i.nodes.find((n) => n.id === i.threadNodeId)
			: undefined;
	const pinned = projectPin ?? threadPin;
	const cloudOnly = i.serverPref === 'cloud' && !pinned;
	const chosenNode =
		!pinned && i.serverPref !== 'auto' && i.serverPref !== 'cloud'
			? i.nodes.find((n) => n.id === i.serverPref)
			: undefined;
	const forced = pinned ?? chosenNode;
	const candidates = forced ? [forced] : i.nodes.filter((n) => n.status === 'online');

	const usable = base
		.filter((m) => {
			// a Synus key runs in the cloud, or on a chosen/pinned server that can use the hub's model proxy
			// a pool (load-balanced group) is served by the hub like a Synus key
			if (m.storage === 'hub' || m.storage === 'pool') return !forced || (forced.status === 'online' && !!forced.caps?.includes('hub_llm'));
			if (cloudOnly) return false;
			const sec = i.secrets.find((s) => s.id === m.secret_id);
			return !!sec && candidates.some((n) => n.status === 'online' && sec.nodes.includes(n.id));
		})
		// server keys first: with "Auto" servers are preferred, the cloud is the fallback
		.sort((a, b) => Number(a.storage !== 'node') - Number(b.storage !== 'node'));

	const firstHub = usable.find((m) => m.storage === 'hub');
	// Auto needs a key the run can use: a Synus key (on a chosen/pinned server through the hub's model
	// proxy) or a key stored on the server (offline still counts: the hub explains with no_server_ready)
	const anyHub = base.find((m) => m.storage === 'hub');
	const holdsKey = (n: SynusNode) => i.secrets.some((s) => s.kind === 'model' && (s.meta as ModelMeta).storage !== 'hub' && s.nodes.includes(n.id));
	const keyServerOnline = !forced && !cloudOnly && i.nodes.some((n) => n.status === 'online' && holdsKey(n));
	const autoAvailable = forced
		? holdsKey(forced) || (!!anyHub && canUseHubModels(forced))
		: !!anyHub || keyServerOnline;
	const explicit = i.model ? usable.find((m) => m.secret_id === i.secretId && m.model === i.model) : undefined;
	const auto =
		autoAvailable &&
		!explicit &&
		(isAutoModel(i.model) || (!i.model && !i.secretId && usable[0]?.storage === 'hub'));

	const selected = auto
		? (firstHub ?? usable[0] ?? anyHub)
		: (explicit ??
			(i.secretId ? usable.find((m) => m.secret_id === i.secretId && !isAutoModel(i.model)) : undefined) ??
			(i.secretId ? usable.find((m) => m.secret_id === i.secretId) : undefined) ??
			usable[0]);

	let nodeId = 'auto';
	// Auto (or a Synus key) without a server runs in the cloud; with a server it stays there.
	// Auto with server "Auto" keeps "auto" when an online server can use the hub's models: the hub
	// then picks that server (and Synus cloud only when none is free).
	const hubServerOnline = i.nodes.some((n) => n.status === 'online' && canUseHubModels(n));
	if (auto && !forced && !cloudOnly && (hubServerOnline || keyServerOnline)) nodeId = 'auto';
	else if ((auto || selected?.storage === 'hub' || selected?.storage === 'pool') && !forced) nodeId = 'cloud';
	else if (!selected && cloudOnly) nodeId = 'cloud';
	else if (threadPin) nodeId = threadPin.id;
	else if (chosenNode) nodeId = chosenNode.id;
	return {
		usable,
		selected,
		nodeId,
		chosenNode,
		pinnedNode: pinned,
		auto,
		autoAvailable,
		secretId: auto ? '' : (selected?.secret_id ?? ''),
		model: auto ? AUTO_MODEL : (selected?.model ?? '')
	};
}

export type Readiness = 'ready' | 'offline' | 'installing' | 'updating' | 'agent_down' | 'error' | 'no_key';

/** Can this server take a run right now? (status, agent health from the link, and a model key it can use.) */
export function nodeReadiness(n: SynusNode, secrets: Secret[] = []): Readiness {
	if (n.status === 'installing' || n.status === 'pending_host_confirm') return 'installing';
	if (n.status === 'updating') return 'updating';
	if (n.status === 'error') return 'error';
	if (n.status === 'offline') return 'offline';
	if (n.install_phase && n.install_phase !== 'done') return 'installing';
	if (n.agent_ok === false) return 'agent_down';
	// no key on this server (the hub may still run one through its proxy, hence only a badge)
	const keyed = secrets.some((s) => s.kind === 'model' && s.nodes.includes(n.id)) ||
		(!!n.caps?.includes('hub_llm') && secrets.some((s) => s.kind === 'model' && (s.meta as ModelMeta).storage === 'hub'));
	if (secrets.length && !keyed) return 'no_key';
	return 'ready';
}

export const READINESS_LABEL: Record<Exclude<Readiness, 'ready'>, string> = {
	offline: 'Offline',
	installing: 'Installing',
	updating: 'Updating',
	agent_down: 'Agent down',
	error: 'Error',
	no_key: 'No model key'
};

/** "Your server <name> is <reason>" for a 409 no_server_ready */
export const NOT_READY_REASON: Record<string, string> = {
	offline: 'offline',
	installing: 'still installing',
	updating: 'updating',
	agent_down: 'running, but its agent is not responding',
	error: 'not working (its install or update failed)',
	no_model_key: 'missing a model key'
};
