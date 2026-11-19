<script lang="ts">
	// Releases: which agent/link bundle the hub serves to servers, with rollback and pin.
	// The hub keeps the last 3 releases. Servers move to the served release when idle.
	import { onMount } from 'svelte';
	import { api, errMessage, releasesApi, type AdminRelease, type ReleaseRollout, type SynusNode } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Input from '../Input.svelte';
	import Spinner from '../Spinner.svelte';

	let list = $state<AdminRelease[] | null>(null);
	let nodes = $state<SynusNode[]>([]);
	let loadError = $state('');
	let busy = $state(false);
	let rollingBack = $state(false);
	let pinning = $state<AdminRelease | null>(null);
	// Wave fields come from newer hubs (updates/rollout.go); every one is optional so
	// an older hub that only knows canary + soak still renders.
	type RolloutWaves = ReleaseRollout & {
		/** percent of servers that may be on the new release after each wave, e.g. [10, 50, 100] */
		waves?: number[];
		/** the wave in progress (0-based) */
		wave?: number;
		soak_minutes?: number;
		/** failed updates (count or 0-1 ratio) in a wave that pause the rollout */
		error_threshold?: number;
		/** failed updates per release id or agent version */
		failures?: Record<string, number>;
	};
	let rollout = $state<RolloutWaves | null>(null);
	let soakMinutes = $state('15');
	let canaryIds = $state<string[]>([]);
	let soakError = $state('');

	async function load() {
		try {
			list = await releasesApi.list();
			loadError = '';
		} catch (e) {
			loadError = errMessage(e);
		}
		try {
			rollout = (await releasesApi.rollout()) as RolloutWaves;
			soakMinutes = String(soakOf(rollout));
			canaryIds = [...rollout.canary_nodes];
		} catch {
			rollout = null; // an older hub: the page works without staged rollout
		}
		try {
			nodes = await api.nodes();
		} catch {
			nodes = []; // counts are a nicety; the list still works
		}
	}
	onMount(() => void load());

	const active = $derived(list?.find((r) => r.active));
	const pinned = $derived(!!active && !active.latest);
	const previous = $derived.by(() => {
		if (!list || !active) return undefined;
		return list[list.indexOf(active) + 1];
	});
	const countFor = (r: AdminRelease) => nodes.filter((n) => n.agent_version === r.agent_version).length;
	// Servers whose last update to this release failed (node.update_failed remembers the
	// version per component); a newer hub may also send rollout.failures.
	const failuresFor = (r: AdminRelease) => {
		const fromNodes = nodes.filter(
			(n) => n.update_failed?.agent === r.agent_version || (!!r.link_version && n.update_failed?.link === r.link_version)
		).length;
		const f = rollout?.failures;
		const fromHub = f ? (f[r.id] ?? f[r.agent_version] ?? 0) : 0;
		return Math.max(fromNodes, Number.isFinite(fromHub) ? fromHub : 0);
	};
	function soakOf(r: RolloutWaves | null): number {
		if (!r) return 15;
		if (typeof r.soak_minutes === 'number' && r.soak_minutes > 0) return Math.round(r.soak_minutes);
		return Math.max(1, Math.round((r.soak_seconds ?? 900) / 60));
	}
	const waves = $derived(
		(rollout?.waves ?? []).filter((p) => typeof p === 'number' && Number.isFinite(p) && p > 0).map((p) => Math.min(100, Math.round(p)))
	);
	const threshold = $derived.by(() => {
		const t = rollout?.error_threshold;
		if (typeof t !== 'number' || !Number.isFinite(t) || t <= 0) return '';
		return t < 1 ? `${Math.round(t * 100)}% of a wave` : `${t} ${t === 1 ? 'server' : 'servers'}`;
	});
	const noCanary = $derived(!!rollout?.enabled && (rollout.canary_nodes ?? []).length === 0);
	const when = (s: number) => new Date(s * 1000).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });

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
	async function rollback() {
		await run(() => releasesApi.rollback(), 'Rolled back. Servers will update when idle.');
		rollingBack = false;
	}
	async function pin() {
		const r = pinning;
		if (!r) return;
		await run(() => releasesApi.pin(r.id), `Pinned ${r.agent_version}. Servers will update when idle.`);
		pinning = null;
	}
	const nodeName = (id: string) => nodes.find((n) => n.id === id)?.name ?? id;
	const paused = $derived(rollout?.enabled && rollout.phase === 'paused');
	const staging = $derived(rollout?.enabled && rollout.phase === 'canary');
	function toggleCanary(id: string) {
		canaryIds = canaryIds.includes(id) ? canaryIds.filter((x) => x !== id) : [...canaryIds, id];
	}
	async function saveRollout() {
		const m = Number(soakMinutes);
		if (!Number.isInteger(m) || m < 1 || m > 10080) {
			soakError = 'Enter a whole number of minutes from 1 to 10080.';
			return;
		}
		soakError = '';
		await run(() => releasesApi.setRollout({ soak_minutes: m, canary_nodes: canaryIds }), 'Rollout settings saved.');
	}
	const resume = () => run(() => releasesApi.resume(), 'Resumed. The canary servers will try the update again.');
	const skip = () => run(() => releasesApi.skip(), 'Skipped. Every server will update when idle.');
	const unpin = () => run(() => releasesApi.unpin(), 'Unpinned. Servers follow the latest release.');
</script>

{#if loadError}
	<p class="text-sm text-danger" role="alert">{loadError}</p>
{:else if !list}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else if list.length === 0}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No releases yet.</p>
{:else}
	<div class="mb-4 flex flex-wrap items-center gap-2">
		<Button variant="secondary" size="sm" disabled={!previous || busy} onclick={() => (rollingBack = true)}>Roll back to previous</Button>
		{#if pinned}<Button variant="ghost" size="sm" disabled={busy} onclick={unpin}>Unpin</Button>{/if}
		{#if !previous}<span class="text-sm text-muted">There is no earlier release to roll back to.</span>{/if}
	</div>
	{#if rollout?.enabled}
		<section class="mb-4 rounded-lg border border-border p-4" aria-label="Staged rollout" data-testid="rollout">
			{#if noCanary}
				<div class="mb-4 rounded-lg border-2 border-waiting px-3 py-2.5" role="alert" data-testid="no-canary">
					<p class="text-label text-waiting">No canary server is flagged</p>
					<p class="mt-0.5 text-sm text-muted">
						The rollout will wait for you. A new release is held at the canary stage until a canary server is online and healthy on it, and the hub may pick any connected server for that. Flag a test server below so you know which one goes first.
					</p>
				</div>
			{/if}
			{#if paused}
				<p class="text-label text-danger" role="status">Paused — canary failed</p>
				<p class="mt-0.5 text-sm text-muted">
					{rollout?.paused_reason || 'A canary server failed the update.'} No other server updates until you resume or skip.
				</p>
				<div class="mt-3 flex flex-wrap gap-2">
					<Button variant="secondary" size="sm" disabled={busy} onclick={resume}>Resume</Button>
					<Button variant="ghost" size="sm" disabled={busy} onclick={skip}>Skip canary</Button>
				</div>
			{:else if staging}
				<p class="text-label">Canary stage</p>
				<p class="mt-0.5 text-sm text-muted">
					{#if rollout && rollout.canaries.length}
						Canary: {rollout.canaries.map(nodeName).join(', ')}. Everyone else updates once each canary has been healthy on the new version for {soakOf(rollout)} minutes.
					{:else}
						Waiting for a canary server to connect.
					{/if}
				</p>
				<div class="mt-3"><Button variant="ghost" size="sm" disabled={busy} onclick={skip}>Skip canary</Button></div>
			{:else}
				<p class="text-label">Staged rollout</p>
				<p class="mt-0.5 text-sm text-muted">The next release goes to the canary servers first, then to everyone.</p>
			{/if}
			{#if waves.length || threshold}
				<dl class="mt-3 grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[auto_1fr]" data-testid="rollout-waves">
					{#if waves.length}
						<dt class="text-muted">Waves</dt>
						<dd class="flex flex-wrap items-center gap-1.5">
							<span>Canary</span>
							{#each waves as p, i (i)}
								<span class="text-subtle" aria-hidden="true">→</span>
								<span class={typeof rollout?.wave === 'number' && rollout.wave === i ? 'font-medium text-accent' : ''}>{p}%</span>
							{/each}
						</dd>
					{/if}
					<dt class="text-muted">Soak per wave</dt>
					<dd>{soakOf(rollout)} minutes</dd>
					{#if threshold}
						<dt class="text-muted">Pauses after</dt>
						<dd>{threshold} failing the update</dd>
					{/if}
				</dl>
			{/if}
			<div class="mt-4 grid gap-3 sm:max-w-xs">
				<Input label="Soak time (minutes)" type="number" bind:value={soakMinutes} error={soakError} hint="Each canary must stay healthy this long before everyone updates." />
			</div>
			<fieldset class="mt-3">
				<legend class="text-sm font-medium">Canary servers</legend>
				<p class="text-xs text-muted">
					{canaryIds.length ? 'New releases go to these servers first.' : 'None chosen: new releases wait here until you pick at least one.'}
				</p>
				{#each nodes as n (n.id)}
					<label class="mt-1.5 flex items-center gap-2 text-sm">
						<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={canaryIds.includes(n.id)} onchange={() => toggleCanary(n.id)} />
						{n.name}
					</label>
				{/each}
			</fieldset>
			<div class="mt-3"><Button variant="secondary" size="sm" disabled={busy} onclick={saveRollout}>Save rollout settings</Button></div>
		</section>
	{/if}
	<ul class="divide-y divide-border border-y border-border" aria-label="Releases">
		{#each list as r (r.id)}
			<li class="flex items-start gap-3 py-3.5" data-testid="release-row" data-id={r.id}>
				<div class="min-w-0 flex-1">
					<p class="flex flex-wrap items-center gap-2 text-label">
						<span>Agent {r.agent_version}</span>
						<span class="font-normal text-muted">Link {r.link_version}</span>
						{#if r.latest}<Badge>Latest</Badge>{/if}
						{#if r.active}<Badge tone="ok">Current</Badge>{/if}
						{#if r.active && !r.latest}<Badge tone="warn">Pinned</Badge>{/if}
						{#if rollout?.enabled && rollout.release_id === r.id && rollout.phase === 'paused'}<Badge tone="err">Paused — canary failed</Badge>{/if}
						{#if rollout?.enabled && rollout.release_id === r.id && rollout.phase === 'canary'}<Badge tone="accent">Canary</Badge>{/if}
					</p>
					<p class="mt-0.5 text-sm text-muted">
						Added {when(r.added_at)} · {countFor(r)} {countFor(r) === 1 ? 'server' : 'servers'} on this agent version
						{#if failuresFor(r) > 0}
							· <span class="text-danger" data-testid="release-failures">{failuresFor(r)} failed to update</span>
						{/if}
					</p>
				</div>
				{#if !r.active}
					<Button variant="ghost" size="sm" label="Pin {r.agent_version}" disabled={busy} onclick={() => (pinning = r)}>Pin</Button>
				{/if}
			</li>
		{/each}
	</ul>
{/if}

<ConfirmModal
	open={rollingBack}
	title="Roll back to the previous release?"
	body="Every server will move to {previous?.agent_version ?? 'the previous release'} when it is idle. Servers in the middle of a run finish first. New releases will not be served until you unpin."
	confirmLabel="Roll back"
	danger
	onconfirm={rollback}
	onclose={() => (rollingBack = false)}
/>
<ConfirmModal
	open={!!pinning}
	title="Pin this release?"
	body="Every server will move to {pinning?.agent_version ?? ''} when it is idle, and stay there until you unpin or a newer release is published."
	confirmLabel="Pin release"
	onconfirm={pin}
	onclose={() => (pinning = null)}
/>
