<script lang="ts">
	// Scheduled jobs, grouped by server. Online servers are managed live through the agent's jobs
	// API (create, edit, pause, run now, delete, history); offline ones show the hub's last copy.
	import { onMount, untrack } from 'svelte';
	import { agentApi, api, type AgentJob, type Schedule } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { until } from '$lib/util/time';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Button from '$lib/components/Button.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import NodeJobs from '$lib/components/agent/NodeJobs.svelte';
	import JobForm from '$lib/components/agent/JobForm.svelte';
	import { Loader } from '$lib/components/agent/load.svelte';

	let cached = $state<Schedule[]>([]);
	let loaders = $state<Record<string, Loader<AgentJob[]>>>({});

	onMount(async () => {
		try {
			cached = await api.schedules();
		} catch (e) {
			toast.err(e);
		}
	});

	const servers = $derived(app.nodes.filter((n) => n.status !== 'pending_host_confirm'));
	const online = $derived(servers.filter((n) => n.status === 'online'));

	// one jobs loader per online server, created (and run) when the server comes online
	$effect(() => {
		const missing = online.filter((n) => !untrack(() => loaders[n.id]));
		if (missing.length === 0) return;
		const add: Record<string, Loader<AgentJob[]>> = {};
		for (const n of missing) add[n.id] = new Loader(() => agentApi.jobs(n.id));
		untrack(() => (loaders = { ...loaders, ...add }));
		for (const l of Object.values(add)) void l.run();
	});

	let formOpen = $state(false);
	let editing = $state<{ nodeId: string; job: AgentJob } | null>(null);
	let createFor = $state('');

	function newJob(nodeId = '') {
		editing = null;
		createFor = nodeId;
		formOpen = true;
	}
	function edit(nodeId: string, job: AgentJob) {
		editing = { nodeId, job };
		formOpen = true;
	}
	function saved(nodeId: string, job: AgentJob) {
		formOpen = false;
		const l = loaders[nodeId];
		if (!l) return;
		const list = l.data ?? [];
		l.data = list.some((x) => x.id === job.id) ? list.map((x) => (x.id === job.id ? job : x)) : [...list, job];
	}
</script>

<svelte:head><title>Scheduled · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader title="Scheduled" subtitle="Recurring jobs your agent runs on its own. Results are posted to chat.">
		{#snippet actions()}
			{#if online.length > 0}<Button variant="primary" size="sm" onclick={() => newJob()}><Icon name="plus" size={16} /> New schedule</Button>{/if}
		{/snippet}
	</PageHeader>

	{#if servers.length === 0}
		<EmptyState icon="clock" title="Nothing scheduled" body="Scheduled jobs run on your own server. Connect one to get started.">
			<Button href="/servers" variant="secondary" size="sm">Connect a server</Button>
		</EmptyState>
	{:else}
		<div class="space-y-10">
			{#each servers as n (n.id)}
				<section aria-labelledby="sch-{n.id}" data-testid="schedule-server" data-node={n.id}>
					<div class="mb-3 flex items-center gap-3">
						<h2 id="sch-{n.id}" class="flex-1 truncate text-lg">{n.name}</h2>
						{#if n.status !== 'online'}<Badge tone="warn">{n.status === 'offline' ? 'Offline' : n.status}</Badge>{/if}
						{#if n.status === 'online'}
							<Button size="sm" variant="ghost" label="New schedule on {n.name}" onclick={() => newJob(n.id)}><Icon name="plus" size={14} /> Add</Button>
						{/if}
					</div>
					{#if n.status === 'online'}
						{#if loaders[n.id]}<NodeJobs node={n} jobs={loaders[n.id]!} onedit={(j) => edit(n.id, j)} />{/if}
					{:else}
						{@const list = cached.filter((s) => s.node_id === n.id)}
						<p class="mb-2 text-sm text-muted">This server is offline. Jobs keep running on it; you can change them once it is back.</p>
						{#if list.length === 0}
							<p class="text-sm text-subtle">No schedules known for this server.</p>
						{:else}
							<ul class="divide-y divide-border border-y border-border">
								{#each list as s (s.id)}
									<li class="py-3">
										<p class="truncate text-base {s.enabled ? '' : 'text-muted'}">{s.name}</p>
										<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-sm text-subtle">
											<code class="font-mono text-xs" style="letter-spacing:0">{s.cron}</code>
											<span aria-hidden="true">·</span>
											<span>{s.enabled ? `Next ${until(s.next_run)}` : 'Paused'}</span>
											{#if s.last_status}<span aria-hidden="true">·</span><span>Last run: {s.last_status}</span>{/if}
										</p>
									</li>
								{/each}
							</ul>
						{/if}
					{/if}
				</section>
			{/each}
		</div>
	{/if}
</div>

<JobForm
	open={formOpen}
	nodes={online}
	job={editing?.job ?? null}
	nodeId={editing?.nodeId ?? createFor}
	onclose={() => (formOpen = false)}
	onsaved={saved}
/>
