// Wiring of the self-contained sub-mocks (settings, nodes, fleet, fleetView, missions, agents,
// agent, memory, pools): each gets the route function, response helpers and accessors into the
// shared store. The handles other domains call at run time are kept on svc (./state.ts).
import { S, save, sleep, rid, emit, json, fail, strip, mine, node, ctxs, fileData, hubKeys, svc, type Owned } from './state';
import { route } from './router';
import { nodeOut } from './servers';
import { isHub } from './models';
import { registerNodesMock } from './nodes';
import { registerFleetMock } from './fleet';
import { registerFleetViewMock } from './fleetView';
import { registerAgentsMock } from './agents';
import { registerSettingsMock } from './settings';
import { registerPoolsMock } from './pools';
import { registerAgentMock } from './agent';
import { registerMissionsMock } from './missions';
import { registerMemoryMock } from './memory';
import type { FileInfo, SynusNode, Task } from '../types';

/** settings, nodes (repair / logs ...), fleet, fleetView, missions, agents (helpers), agent admin proxy */
export function registerSubmocks() {
	// GET/PATCH /api/me/settings (mock/settings.ts)
	registerSettingsMock({ route: (method, path, h) => route(method, path, true, h), json, fail });

	// retry-install / repair / logs / restart / accept_delegations (mock/nodes.ts)
	registerNodesMock({
		route: (method, path, h) => route(method, path, true, h),
		getNode: async (uid, id) => {
			const n = node(uid, id);
			return n ? (strip(n) as SynusNode) : undefined;
		},
		// the hooks pass uid '' (any user's node)
		patchNode: async (uid, id, fields) => {
			const n = S.nodes.find((x) => x.id === id && (!uid || x.user_id === uid));
			if (!n) return;
			Object.assign(n, fields);
			save();
			emit(n.user_id, 'node_status', { node: nodeOut(n) });
		},
		progress: (uid, id, phase, line) => {
			const uids = uid ? [uid] : [S.nodes.find((x) => x.id === id)?.user_id ?? ''];
			for (const u of uids) emit(u, 'node_status', { node: id, ...(phase ? { phase } : {}), ...(line ? { log_line: line } : {}) });
		},
		json,
		fail
	});
	// fleet plans and claims (mock/fleet.ts)
	registerFleetMock({ route: (method, path, h) => route(method, path, true, h), json, fail });
	registerFleetViewMock({ route: (method, path, h) => route(method, path, true, h), json, threads: (uid) => S.threads.filter((t) => t.user_id === uid) });
	// missions, per-chat Bypass, seen marks, digest and unread (mock/missions.ts)
	svc.missions = registerMissionsMock({
		route: (method, path, h) => route(method, path, true, h),
		json,
		fail,
		emit,
		save,
		store: () => S,
		threads: () => S.threads,
		tasks: () => S.tasks,
		messages: () => S.messages,
		files: () => S.files,
		pending: (uid, threadId) =>
			S.tasks
				.filter((t) => t.user_id === uid && t.thread_id === threadId && t.status === 'waiting' && ctxs.get(t.id)?.pendingId)
				.map((t) => ({ task_id: t.id, kind: 'approval' as const, text: `“${t.title}” is waiting for your answer.` }))
	});
	svc.agents = registerAgentsMock({
		route: (method, path, h) => route(method, path, true, h),
		json,
		fail,
		emit,
		wait: (n) => sleep(n).then(() => true),
		getTask: (uid, id) => S.tasks.find((t) => t.id === id && t.user_id === uid),
		addMessage: (msg) => {
			S.messages.push(msg);
			save();
		},
		bypass: (uid, threadId) => svc.missions.bypass(uid, threadId),
		addFile: (uid, f) => {
			const file: Owned<FileInfo> = {
				id: rid('fil'), user_id: uid, name: f.name, mime: f.mime, size: f.content.length,
				created_at: new Date().toISOString(), task_id: f.task_id, thread_id: f.thread_id
			};
			fileData.set(file.id, new Blob([f.content], { type: f.mime }));
			S.files.push(file);
			save();
			return strip(file) as FileInfo;
		},
		startTask: (uid, threadId, title) => {
			const thr = S.threads.find((x) => x.id === threadId && x.user_id === uid);
			const task: Owned<Task> = {
				id: rid('tsk'), user_id: uid, thread_id: threadId, node_id: thr?.node_id || 'mock', title: title.slice(0, 80),
				status: 'running', mode: 'fast', model: 'mock-model', started_at: Date.now(), finished_at: null, steps_done: 0
			};
			S.tasks.push(task);
			if (thr) thr.updated_at = Date.now();
			save();
			emit(uid, 'task_update', strip(task), threadId);
			return task;
		}
	});
	// agent admin proxy: /api/nodes/{id}/agent/*, /agent-config, /platform-token (mock/agent.ts)
	registerAgentMock({
		route: (method, path, h) => route(method, path, true, h),
		getNode: (uid, id) => node(uid, id),
		state: () => S.nodeAgents,
		save
	});
}

/** shared memory + notes, and model pools (the hub order puts these after GET /api/secrets) */
export function registerMemoryAndPools() {
	registerMemoryMock({ route: (method, path, h) => route(method, path, true, h), json, fail }); // shared memory + notes (mock/memory.ts)
	// model pools (mock/pools.ts): GET/POST /api/pools, PUT/DELETE /api/pools/{id}, /test, /health
	svc.pools = registerPoolsMock({
		route: (method, path, h) => route(method, path, true, h),
		json,
		fail,
		keys: (uid) => mine(S.secrets, uid).filter((s) => s.kind === 'model').map((s) => ({ id: s.id, label: s.label, hub: isHub(s) })),
		keyValue: (id) => hubKeys.get(id)
	});
}
