// Which models can run where, and which node_id to send. Shared by the composer and "Retry".
//
// - A key stored on Synus ("hub") runs in the Synus cloud: node_id "cloud".
// - A key locked to a server ("node") runs on a server that holds it: node_id "auto" or that server.
// - A project pinned to a server can only use that server's keys.
import type { HubModel, ModelMeta, Secret, SynusNode } from '$lib/api/types';

export interface RunInput {
	models: HubModel[];
	secrets: Secret[];
	nodes: SynusNode[];
	/** the project's server, when it has one */
	pinnedNodeId?: string | null;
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
}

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

export function resolveRun(i: RunInput): RunTarget {
	const base = i.models.length ? i.models : modelsFromSecrets(i.secrets);
	const pinned = i.pinnedNodeId ? i.nodes.find((n) => n.id === i.pinnedNodeId) : undefined;
	const cloudOnly = i.serverPref === 'cloud' && !i.pinnedNodeId;
	const chosenNode =
		!pinned && i.serverPref !== 'auto' && i.serverPref !== 'cloud'
			? i.nodes.find((n) => n.id === i.serverPref)
			: undefined;
	const forced = pinned ?? chosenNode;
	const candidates = forced ? [forced] : i.nodes.filter((n) => n.status === 'online');

	const usable = base
		.filter((m) => {
			if (m.storage === 'hub') return !forced;
			if (cloudOnly) return false;
			const sec = i.secrets.find((s) => s.id === m.secret_id);
			return !!sec && candidates.some((n) => n.status === 'online' && sec.nodes.includes(n.id));
		})
		// server keys first: with "Auto" servers are preferred, the cloud is the fallback
		.sort((a, b) => Number(a.storage === 'hub') - Number(b.storage === 'hub'));

	const selected =
		usable.find((m) => m.secret_id === i.secretId && m.model === i.model) ??
		usable.find((m) => m.secret_id === i.secretId) ??
		usable[0];

	let nodeId = 'auto';
	if (selected?.storage === 'hub') nodeId = 'cloud';
	else if (!selected && cloudOnly) nodeId = 'cloud';
	else if (chosenNode) nodeId = chosenNode.id;
	return { usable, selected, nodeId, chosenNode };
}
