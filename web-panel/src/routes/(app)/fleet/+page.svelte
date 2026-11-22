<script lang="ts">
	// Fleet: every run and helper across all servers and projects (autonomy contract 6.4).
	// Server cards on top (press one to narrow the list), then one virtualized list grouped by server
	// or by project, with Needs you / Working / Queued / Done filters. Refreshes every few seconds
	// while the tab is visible.
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import type { FleetView } from '$lib/api/types';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import VirtualList from '$lib/components/VirtualList.svelte';
	import FleetServerCard from '$lib/components/fleet/FleetServerCard.svelte';
	import FleetTaskRow from '$lib/components/fleet/FleetTaskRow.svelte';
	import { FILTER_LABEL, buildRows, bucket, type FleetFilter, type FleetGroup, type FleetRow } from '$lib/components/fleet/fleet';

	const REFRESH_MS = 4000;
	const ROW_H = 52;

	let data = $state<FleetView | null>(null);
	let error = $state('');
	let group = $state<FleetGroup>('server');
	let filter = $state<FleetFilter>('all');
	let onlyServer = $state<string | null>(null);

	async function refresh() {
		try {
			data = await api.fleet();
			error = '';
		} catch (e) {
			// keep the last good view on screen; just say it is stale
			error = e instanceof Error ? e.message : 'Could not load the fleet.';
		}
	}

	onMount(() => {
		void refresh();
		const timer = setInterval(() => {
			if (typeof document === 'undefined' || !document.hidden) void refresh();
		}, REFRESH_MS);
		const onVis = () => !document.hidden && void refresh();
		document.addEventListener('visibilitychange', onVis);
		return () => {
			clearInterval(timer);
			document.removeEventListener('visibilitychange', onVis);
		};
	});

	const tasks = $derived(data?.tasks ?? []);
	const servers = $derived(data?.servers ?? []);
	const scoped = $derived(onlyServer ? tasks.filter((t) => t.node_id === onlyServer) : tasks);
	const counts = $derived({
		all: scoped.length,
		needs: scoped.filter((t) => bucket(t) === 'needs').length,
		working: scoped.filter((t) => bucket(t) === 'working').length,
		queued: scoped.filter((t) => bucket(t) === 'queued').length,
		done: scoped.filter((t) => bucket(t) === 'done').length
	});
	const needsByServer = $derived(
		tasks.reduce<Record<string, number>>((m, t) => {
			if (t.node_id && bucket(t) === 'needs') m[t.node_id] = (m[t.node_id] ?? 0) + 1;
			return m;
		}, {})
	);
	const rows = $derived(buildRows(tasks, servers, group, filter, onlyServer));
	const filters = $derived(
		(Object.keys(FILTER_LABEL) as FleetFilter[]).map((f) => ({
			value: f,
			label: FILTER_LABEL[f],
			count: f === 'all' ? undefined : counts[f]
		}))
	);
	const selectedName = $derived(servers.find((s) => s.id === onlyServer)?.name);

	const subtitle = $derived.by(() => {
		if (!data) return 'Everything your agents are doing, on every server.';
		const parts = [`${counts.working} working`];
		if (counts.needs) parts.unshift(`${counts.needs} need you`);
		if (counts.queued) parts.push(`${counts.queued} queued`);
		return parts.join(' · ');
	});

	const pickServer = (id: string) => (onlyServer = onlyServer === id ? null : id);
</script>

<svelte:head><title>Fleet · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-4xl px-5 py-10 sm:px-8" data-testid="fleet-page">
	<PageHeader title="Fleet" {subtitle}>
		{#snippet actions()}
			<Segmented
				size="sm"
				label="Group by"
				options={[
					{ value: 'server', label: 'Server' },
					{ value: 'project', label: 'Project' }
				]}
				bind:value={group}
			/>
		{/snippet}
	</PageHeader>

	{#if !data && !error}
		<div class="flex justify-center py-16"><Spinner /></div>
	{:else if !data}
		<EmptyState title="Fleet is not available" body={error} />
	{:else}
		{#if servers.length}
			<section aria-label="Servers" class="mb-8 grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
				{#each servers as s (s.id)}
					<FleetServerCard server={s} selected={onlyServer === s.id} needs={needsByServer[s.id] ?? 0} onselect={pickServer} />
				{/each}
			</section>
		{/if}

		<div class="mb-3 flex flex-wrap items-center gap-3">
			<Segmented size="sm" label="Show" options={filters} bind:value={filter} />
			{#if selectedName}
				<button type="button" class="chip" aria-pressed="true" onclick={() => (onlyServer = null)}>
					On {selectedName} <span aria-hidden="true">×</span><span class="sr-only">, show all servers</span>
				</button>
			{/if}
			{#if error}<span class="meta" role="status">Not updating right now</span>{/if}
		</div>

		{#if rows.length === 0}
			<p class="py-12 text-center text-sm text-muted">
				{filter === 'needs' ? 'Nothing needs you right now.' : 'Nothing here right now.'}
			</p>
		{:else}
			<div class="h-[68vh] min-h-[360px] rounded-card border border-border">
				<VirtualList items={rows} itemHeight={ROW_H} key={(r: FleetRow) => r.id} label="Tasks" class="p-1">
					{#snippet children(row: FleetRow)}
						{#if row.kind === 'head'}
							<div class="flex h-full items-end gap-2 px-3 pb-2">
								<span class="text-label font-medium text-fg">{row.label}</span>
								<span class="meta">{row.detail}</span>
							</div>
						{:else}
							<FleetTaskRow task={row.task} sub={row.sub} />
						{/if}
					{/snippet}
				</VirtualList>
			</div>
		{/if}
	{/if}
</div>
