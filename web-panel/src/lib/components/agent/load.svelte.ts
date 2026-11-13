// Small async loader for the agent tabs: data + loading + error, re-runnable.
import { ApiError } from '$lib/api/client';

export class Loader<T> {
	data = $state<T | undefined>(undefined);
	loading = $state(true);
	error = $state<unknown>(null);
	private fn: () => Promise<T>;
	constructor(fn: () => Promise<T>) {
		this.fn = fn;
	}
	async run(): Promise<void> {
		this.loading = true;
		this.error = null;
		try {
			this.data = await this.fn();
		} catch (e) {
			this.error = e;
		} finally {
			this.loading = false;
		}
	}
}

export type NoticeKind = 'offline' | 'unsupported' | 'error';

/** Sort an agent-proxy failure into what the person can do about it. */
export function noticeKind(e: unknown): NoticeKind {
	if (e instanceof ApiError) {
		if (e.code === 'node_offline' || e.code === 'node_unreachable' || e.status === 409 || e.status === 503) return 'offline';
		if (e.code === 'not_implemented' || e.code === 'unsupported' || e.status === 501) return 'unsupported';
	}
	return 'error';
}
