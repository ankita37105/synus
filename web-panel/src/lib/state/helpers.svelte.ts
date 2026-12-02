// Helpers the user cleared from the sidebar agents tree. A delegated child task is dismissed on the
// hub (POST /api/tasks/{id}/dismiss; other tabs hear a `task_dismissed` event and GET /api/tasks
// leaves it out). A subagent row of a task has no hub record of its own, so it is only remembered in
// this browser. History is never touched: the chat's run block still shows every helper.
//
// Leaf module: live.svelte.ts imports it, so it must not import live or agents.
import { api } from '$lib/api';
import { toast } from './toast.svelte';

export const DISMISSED_KEY = 'synus.helpers.dismissed';
const KEEP = 500;

/** what the tree needs to dismiss one helper: a child task id, or "taskId/agentId" for a subagent row */
export interface HelperRef {
	key: string;
	kind: 'task' | 'agent';
	threadId: string;
}

function load(): string[] {
	try {
		const v = JSON.parse(globalThis.localStorage?.getItem(DISMISSED_KEY) ?? '[]');
		return Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(-KEEP) : [];
	} catch {
		return [];
	}
}

class Helpers {
	/** helper key -> true */
	dismissed = $state<Record<string, true>>(Object.fromEntries(load().map((k) => [k, true as const])));
	/** keys with a request in flight (disable the x) */
	busy = $state<Record<string, true>>({});

	isDismissed(key: string): boolean {
		return !!this.dismissed[key];
	}

	private save() {
		try {
			// only subagent rows need to survive a reload; dismissed tasks are gone from the hub list
			const keys = Object.keys(this.dismissed).filter((k) => k.includes('/')).slice(-KEEP);
			globalThis.localStorage?.setItem(DISMISSED_KEY, JSON.stringify(keys));
		} catch {
			/* ignore */
		}
	}

	/** a `task_dismissed` event (another tab) or an optimistic local change */
	markDismissed(keys: string[]) {
		const next = { ...this.dismissed };
		for (const k of keys) if (k) next[k] = true;
		this.dismissed = next;
		this.save();
	}

	private restore(keys: string[]) {
		const next = { ...this.dismissed };
		for (const k of keys) delete next[k];
		this.dismissed = next;
		this.save();
	}

	/** dismiss one helper; undone again if the hub refuses */
	async dismiss(h: HelperRef): Promise<boolean> {
		if (this.busy[h.key]) return false;
		this.markDismissed([h.key]);
		if (h.kind !== 'task') return true;
		this.busy = { ...this.busy, [h.key]: true };
		try {
			await api.dismissTask(h.key);
			return true;
		} catch (e) {
			this.restore([h.key]);
			toast.err(e);
			return false;
		} finally {
			const next = { ...this.busy };
			delete next[h.key];
			this.busy = next;
		}
	}

	/** dismiss every given failed helper, one hub call per chat that has failed child tasks */
	async clearFailed(list: HelperRef[]): Promise<boolean> {
		if (!list.length) return true;
		const keys = list.map((h) => h.key);
		this.markDismissed(keys);
		const threads = [...new Set(list.filter((h) => h.kind === 'task' && h.threadId).map((h) => h.threadId))];
		const failed: string[] = [];
		for (const th of threads) {
			try {
				await api.dismissHelpers(th, 'failed');
			} catch (e) {
				toast.err(e);
				failed.push(th);
			}
		}
		if (failed.length) this.restore(list.filter((h) => h.kind === 'task' && failed.includes(h.threadId)).map((h) => h.key));
		return !failed.length;
	}

	reset() {
		this.dismissed = {};
		this.busy = {};
	}
}

export const helpers = new Helpers();
