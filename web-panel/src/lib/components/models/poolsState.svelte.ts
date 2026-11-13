// Shared state of the Models settings: the user's pools and the live health of every member.
// Health lives in memory on the hub, so it is re-read now and then while the section is open.
import { poolsApi, type MemberHealth, type Pool } from '$lib/api/pools';

class PoolsState {
	pools = $state<Pool[]>([]);
	/** pool id -> member health */
	health = $state<Record<string, MemberHealth[]>>({});
	loaded = $state(false);
	/** the hub has no pools (older hub): hide the feature quietly */
	unavailable = $state(false);
	error = $state('');

	async load() {
		try {
			this.pools = await poolsApi.list();
			this.unavailable = false;
			this.error = '';
			await this.refreshHealth();
		} catch (e) {
			const code = (e as { code?: string; status?: number })?.code;
			if (code === 'pools_unavailable' || (e as { status?: number })?.status === 404) this.unavailable = true;
			else this.error = e instanceof Error ? e.message : 'Could not load your groups.';
		} finally {
			this.loaded = true;
		}
	}

	async refreshHealth(ids: string[] = this.pools.map((p) => p.id)) {
		const next = { ...this.health };
		await Promise.all(
			ids.map(async (id) => {
				try {
					next[id] = (await poolsApi.health(id)).members;
				} catch {
					/* keep the last known health */
				}
			})
		);
		for (const id of Object.keys(next)) if (!this.pools.some((p) => p.id === id)) delete next[id];
		this.health = next;
	}

	healthOf(poolId: string, secretId: string, model: string): MemberHealth | undefined {
		return this.health[poolId]?.find((h) => h.secret_id === secretId && h.model === model);
	}

	/** pools that use a key */
	poolsUsing(secretId: string): Pool[] {
		return this.pools.filter((p) => p.members.some((m) => m.secret_id === secretId));
	}

	/** a key the hub got a 401/403 from, in any pool */
	authFailed(secretId: string): boolean {
		return Object.values(this.health).some((l) => l.some((h) => h.secret_id === secretId && (h.auth_failed || h.state === 'auth_failed')));
	}

	upsert(p: Pool) {
		this.pools = this.pools.some((x) => x.id === p.id) ? this.pools.map((x) => (x.id === p.id ? p : x)) : [...this.pools, p];
	}
	remove(id: string) {
		this.pools = this.pools.filter((p) => p.id !== id);
	}
	reset() {
		this.pools = [];
		this.health = {};
		this.loaded = false;
	}
}

export const poolsState = new PoolsState();
