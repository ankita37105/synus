<script lang="ts">
	// Fleet: every server with its agent / link / installer version, what the update
	// scheduler is doing with it, the last update error and its canary flag
	// (GET /api/admin/releases/fleet, read-only). The actions reuse the release routes:
	// push (open the rollout for everyone), resume, roll back, pin, and canary flags.
	// An older hub without the fleet route shows a short notice; nothing else breaks.
	import { onDestroy, onMount } from 'svelte';
	import { errMessage, releasesApi, request, type AdminRelease } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Segmented from '../Segmented.svelte';
	import Spinner from '../Spinner.svelte';

	type UpdateState =
		| 'up_to_date'
		| 'outdated'
		| 'updating'
		| 'queued'
		| 'waiting_busy'
		| 'failed'
		| 'held'
		| 'auto_off'
		| 'unknown';
	interface FleetNode {
		id: string;
		name: string;
		user_id: string;
		user_email: string;
		online: boolean;
		status: string;
		last_seen?: number;
		agent_version: string;
		link_version: string;
		installer_version: string;
		outdated: { agent: boolean; link: boolean; installer: boolean };
		update_state: UpdateState;
		update_component?: string;
		update_version?: string;
		installer_hold?: string;
		last_error?: string;
		last_error_code?: string;
		last_error_at?: number;
		failed: Record<string, string>;
		canary: boolean;
		canary_flagged: boolean;
		canary_healthy_since?: number;
		rollout_allowed: boolean;
		rollout_failed: boolean;
		auto_update: boolean;
	}
	interface FleetRollout {
		enabled: boolean;
		release_id: string;
		phase: 'canary' | 'wave' | 'open' | 'paused';
		paused_reason?: string;
		soak_minutes?: number;
		canary_nodes: string[];
		wave?: number;
		waves?: number[];
	}
	interface Fleet {
		target: {
			available: boolean;
			release_id: string;
			agent_version: string;
			link_version: string;
			installer_version: string;
			pinned: boolean;
		};
		rollout: FleetRollout;
		counts: { total: number; online: number; outdated: number; failed: number; updating: number; canary: number };
		nodes: FleetNode[];
		truncated?: boolean;
	}
	type Filter = 'all' | 'outdated' | 'failed' | 'canary';

	let fleet = $state<Fleet | null>(null);
	let releases = $state<AdminRelease[]>([]);
	let loadError = $state('');
	let unsupported = $state(false);
	let busy = $state(false);
	let filter = $state<Filter>('all');
	let q = $state('');
	let pinId = $state('');
	let confirm = $state<'push' | 'rollback' | 'pin' | null>(null);
	let timer: ReturnType<typeof setInterval> | undefined;

	async function load() {
		try {
			fleet = await request<Fleet>('/api/admin/releases/fleet');
			loadError = '';
			unsupported = false;
		} catch (e) {
			const status = (e as { status?: number })?.status;
			if (status === 404 || status === 405) unsupported = true;
			else loadError = errMessage(e);
		}
		try {
			releases = await releasesApi.list();
		} catch {
			releases = []; // no history volume: pin and rollback are hidden
		}
	}
	onMount(() => {
		void load();
		timer = setInterval(() => {
			if (!busy && document.visibilityState === 'visible') void load();
		}, 15000);
	});
	onDestroy(() => clearInterval(timer));

	const isFailed = (n: FleetNode) => n.update_state === 'failed' || n.rollout_failed || !!n.last_error;
	const isOutdated = (n: FleetNode) => n.outdated.agent || n.outdated.link || n.outdated.installer;
	const isCanary = (n: FleetNode) => n.canary || n.canary_flagged;
	const shown = $derived.by(() => {
		const all = fleet?.nodes ?? [];
		const needle = q.trim().toLowerCase();
		return all.filter((n) => {
			if (filter === 'outdated' && !isOutdated(n)) return false;
			if (filter === 'failed' && !isFailed(n)) return false;
			if (filter === 'canary' && !isCanary(n)) return false;
			if (!needle) return true;
			return [n.name, n.id, n.user_email].some((s) => (s ?? '').toLowerCase().includes(needle));
		});
	});
	const filters = $derived<{ value: Filter; label: string; count?: number }[]>([
		{ value: 'all', label: 'All', count: fleet?.counts.total },
		{ value: 'outdated', label: 'Outdated', count: fleet?.counts.outdated },
		{ value: 'failed', label: 'Failed', count: (fleet?.nodes ?? []).filter(isFailed).length },
		{ value: 'canary', label: 'Canary', count: fleet?.counts.canary }
	]);

	const ro = $derived(fleet?.rollout);
	const gated = $derived(!!ro?.enabled && (ro.phase === 'canary' || ro.phase === 'wave' || ro.phase === 'paused'));
	const active = $derived(releases.find((r) => r.active));
	const previous = $derived(active ? releases[releases.indexOf(active) + 1] : undefined);
	const pinChoices = $derived(releases.filter((r) => !r.active));
	const pinTarget = $derived(releases.find((r) => r.id === pinId));

	const stateLabel: Record<UpdateState, string> = {
		up_to_date: 'Up to date',
		outdated: 'Outdated',
		updating: 'Updating',
		queued: 'Queued',
		waiting_busy: 'Waits for run',
		failed: 'Failed',
		held: 'Held by rollout',
		auto_off: 'Auto-update off',
		unknown: 'Unknown'
	};
	const stateTone: Record<UpdateState, 'neutral' | 'accent' | 'ok' | 'warn' | 'err'> = {
		up_to_date: 'ok',
		outdated: 'warn',
		updating: 'accent',
		queued: 'accent',
		waiting_busy: 'accent',
		failed: 'err',
		held: 'neutral',
		auto_off: 'neutral',
		unknown: 'neutral'
	};
	const phaseText = (r: FleetRollout | undefined) => {
		if (!r?.enabled) return 'Staged rollout off: every server updates when idle';
		switch (r.phase) {
			case 'canary':
				return 'Canary stage';
			case 'wave': {
				const p = typeof r.wave === 'number' ? r.waves?.[r.wave] : undefined;
				return p ? `Wave ${(r.wave ?? 0) + 1} (${p}%)` : 'Rolling out in waves';
			}
			case 'paused':
				return 'Paused';
			default:
				return 'Open: every server updates when idle';
		}
	};
	const ago = (s?: number) => {
		if (!s) return '';
		const d = Math.max(0, Math.floor(Date.now() / 1000 - s));
		if (d < 90) return 'just now';
		if (d < 5400) return `${Math.round(d / 60)} min ago`;
		if (d < 129600) return `${Math.round(d / 3600)} h ago`;
		return `${Math.round(d / 86400)} d ago`;
	};

	async function run(fn: () => Promise<unknown>, ok: string) {
		busy = true;
		try {
			await fn();
			toast.ok(ok);
			await load();
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
	const push = () =>
		run(() => releasesApi.skip(), 'Update pushed. Every server updates when idle.').finally(() => (confirm = null));
	const resume = () => run(() => releasesApi.resume(), 'Resumed. The failing servers will try the update again.');
	const rollback = () =>
		run(() => releasesApi.rollback(), 'Rolled back. Servers will update when idle.').finally(() => (confirm = null));
	const pin = () => {
		const id = pinId;
		return run(() => releasesApi.pin(id), 'Pinned. Servers will update when idle.').finally(() => {
			confirm = null;
			pinId = '';
		});
	};
	function toggleCanary(n: FleetNode) {
		const cur = ro?.canary_nodes ?? [];
		const next = cur.includes(n.id) ? cur.filter((x) => x !== n.id) : [...cur, n.id];
		// soak_minutes 0 keeps the hub's current soak time.
		void run(
			() => releasesApi.setRollout({ soak_minutes: 0, canary_nodes: next }),
			cur.includes(n.id) ? `${n.name || n.id} is no longer a canary.` : `${n.name || n.id} is now a canary.`
		);
	}
</script>

{#if unsupported}
	<p class="text-sm text-muted">This hub does not report the fleet yet. Update the hub to see every server's update state here.</p>
{:else if loadError && !fleet}
	<p class="text-sm text-danger" role="alert">{loadError}</p>
{:else if !fleet}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else}
	<div class="rounded-lg border border-border p-4" data-testid="fleet-summary">
		<div class="flex flex-wrap items-start justify-between gap-3">
			<div class="min-w-0">
				<p class="flex flex-wrap items-center gap-2 text-label">
					{#if fleet.target.available}
						<span>Serving agent {fleet.target.agent_version}</span>
						<span class="font-normal text-muted">link {fleet.target.link_version}</span>
						{#if fleet.target.installer_version}
							<span class="font-normal text-muted">installer {fleet.target.installer_version}</span>
						{/if}
						{#if fleet.target.pinned}<Badge tone="warn">Pinned</Badge>{/if}
					{:else}
						<span>No release is published on this hub</span>
					{/if}
				</p>
				<p class="mt-0.5 text-sm text-muted">
					{phaseText(ro)}
					{#if ro?.phase === 'paused' && ro.paused_reason}: {ro.paused_reason}{/if}
				</p>
				<p class="mt-1 text-sm text-muted">
					{fleet.counts.total} servers · {fleet.counts.online} online · {fleet.counts.outdated} outdated ·
					{fleet.counts.updating} updating ·
					<span class={fleet.counts.failed ? 'text-danger' : ''}>{fleet.counts.failed} failed</span>
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				<Button
					variant="primary"
					size="sm"
					disabled={busy || !gated}
					label={gated ? 'Push the current release to every server now' : 'Every server already gets the current release'}
					onclick={() => (confirm = 'push')}>Push update to all</Button
				>
				{#if ro?.phase === 'paused'}
					<Button variant="secondary" size="sm" disabled={busy} onclick={resume}>Resume</Button>
				{/if}
				<Button variant="ghost" size="sm" disabled={busy} onclick={() => void load()}>Refresh</Button>
			</div>
		</div>
		{#if releases.length}
			<div class="mt-3 flex flex-wrap items-center gap-2 border-t border-border pt-3">
				<Button variant="secondary" size="sm" disabled={busy || !previous} onclick={() => (confirm = 'rollback')}>
					Roll back{previous ? ` to ${previous.agent_version}` : ''}
				</Button>
				{#if pinChoices.length}
					<label class="flex items-center gap-2 text-sm">
						<span class="text-muted">Pin</span>
						<select
							class="h-8 rounded-md border border-border bg-transparent px-2 text-sm"
							bind:value={pinId}
							aria-label="Release to pin"
						>
							<option value="">Choose a release</option>
							{#each pinChoices as r (r.id)}
								<option value={r.id}>Agent {r.agent_version} · link {r.link_version}</option>
							{/each}
						</select>
					</label>
					<Button variant="ghost" size="sm" disabled={busy || !pinId} onclick={() => (confirm = 'pin')}>Pin</Button>
				{/if}
			</div>
		{/if}
	</div>

	<div class="mt-4 flex flex-wrap items-center gap-3">
		<Segmented options={filters} bind:value={filter} label="Filter servers" size="sm" />
		<input
			type="search"
			class="h-8 min-w-0 flex-1 rounded-full border border-border bg-transparent px-3 text-[16px] sm:max-w-xs md:text-sm"
			placeholder="Search server or user"
			aria-label="Search server or user"
			bind:value={q}
		/>
	</div>
	{#if loadError}<p class="mt-2 text-sm text-danger" role="alert">{loadError}</p>{/if}
	{#if fleet.truncated}<p class="mt-2 text-xs text-muted">Showing the first {fleet.counts.total} servers.</p>{/if}

	{#if shown.length === 0}
		<p class="mt-3 rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">
			No servers match.
		</p>
	{:else}
		<div class="mt-3 overflow-x-auto">
			<table class="w-full min-w-[720px] text-left text-sm" data-testid="fleet-table">
				<thead class="text-xs text-muted">
					<tr class="border-b border-border">
						<th class="py-2 pr-3 font-medium">Server</th>
						<th class="py-2 pr-3 font-medium">Agent</th>
						<th class="py-2 pr-3 font-medium">Link</th>
						<th class="py-2 pr-3 font-medium">Installer</th>
						<th class="py-2 pr-3 font-medium">Update</th>
						<th class="py-2 pr-3 font-medium">Last error</th>
						<th class="py-2 font-medium"><span class="sr-only">Canary</span></th>
					</tr>
				</thead>
				<tbody class="divide-y divide-border">
					{#each shown as n (n.id)}
						<tr data-testid="fleet-row" data-id={n.id} data-state={n.update_state}>
							<td class="py-2.5 pr-3 align-top">
								<p class="flex items-center gap-1.5 font-medium">
									<span
										class="inline-block h-2 w-2 shrink-0 rounded-full {n.online ? 'bg-done' : 'bg-[var(--border-strong)]'}"
										aria-label={n.online ? 'online' : 'offline'}
									></span>
									<span class="truncate">{n.name || n.id}</span>
								</p>
								<p class="truncate text-xs text-muted">{n.user_email || n.user_id}{#if !n.online && n.last_seen} · seen {ago(n.last_seen)}{/if}</p>
							</td>
							<td class="py-2.5 pr-3 align-top font-mono text-xs {n.outdated.agent ? 'text-waiting' : ''}">{n.agent_version || '—'}</td>
							<td class="py-2.5 pr-3 align-top font-mono text-xs {n.outdated.link ? 'text-waiting' : ''}">{n.link_version || '—'}</td>
							<td class="py-2.5 pr-3 align-top font-mono text-xs {n.outdated.installer ? 'text-waiting' : ''}" title={n.installer_hold ? `Installer: ${n.installer_hold}` : ''}>
								{n.installer_version || '—'}
							</td>
							<td class="py-2.5 pr-3 align-top">
								<Badge tone={stateTone[n.update_state] ?? 'neutral'}>{stateLabel[n.update_state] ?? n.update_state}</Badge>
								{#if n.update_component}
									<p class="mt-0.5 text-xs text-muted">{n.update_component}{n.update_version ? ` ${n.update_version}` : ''}</p>
								{/if}
								{#if n.rollout_failed}<p class="mt-0.5 text-xs text-danger">Counted against the rollout</p>{/if}
							</td>
							<td class="max-w-[16rem] py-2.5 pr-3 align-top text-xs">
								{#if n.last_error}
									<p class="line-clamp-2 text-danger" title={n.last_error}>{n.last_error_code || n.last_error}</p>
									{#if n.last_error_at}<p class="text-muted">{ago(n.last_error_at)}</p>{/if}
								{:else}
									<span class="text-subtle">—</span>
								{/if}
							</td>
							<td class="py-2.5 align-top text-right">
								<div class="flex items-center justify-end gap-1.5">
									{#if n.canary}<Badge tone="accent">Canary</Badge>{/if}
									{#if ro?.enabled}
										<Button
											variant="ghost"
											size="sm"
											disabled={busy}
											label={n.canary_flagged ? `Unmark ${n.name || n.id} as canary` : `Mark ${n.name || n.id} as canary`}
											onclick={() => toggleCanary(n)}>{n.canary_flagged ? 'Unmark' : 'Mark canary'}</Button
										>
									{/if}
								</div>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
{/if}

<ConfirmModal
	open={confirm === 'push'}
	title="Push the update to every server?"
	body="This skips the remaining canary and wave stages. Every server moves to agent {fleet?.target.agent_version ?? ''} when it is idle; servers in the middle of a run finish first, and servers whose owner turned automatic updates off are left alone."
	confirmLabel="Push update"
	onconfirm={push}
	onclose={() => (confirm = null)}
/>
<ConfirmModal
	open={confirm === 'rollback'}
	title="Roll back to the previous release?"
	body="Every server will move to {previous?.agent_version ?? 'the previous release'} when it is idle. New releases will not be served until you unpin."
	confirmLabel="Roll back"
	danger
	onconfirm={rollback}
	onclose={() => (confirm = null)}
/>
<ConfirmModal
	open={confirm === 'pin'}
	title="Pin this release?"
	body="Every server will move to agent {pinTarget?.agent_version ?? ''} when it is idle, and stay there until you unpin or a newer release is published."
	confirmLabel="Pin release"
	onconfirm={pin}
	onclose={() => (confirm = null)}
/>
