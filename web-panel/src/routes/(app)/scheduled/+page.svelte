<script lang="ts">
	// Scheduled jobs, grouped by server. Online servers are managed live through the agent's jobs
	// API (create, edit, pause, run now, delete, history); offline ones show the hub's last copy.
	import { onMount, untrack } from 'svelte';
	import { agentApi, api, type AgentJob, type Schedule } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { lastRunText, nextRunText } from '$lib/components/ScheduleTime';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Button from '$lib/components/Button.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import ScheduleJobList from '$lib/components/ScheduleJobList.svelte';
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

<svelte:head><title>Server jobs (legacy) · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader title="Server jobs (legacy)" subtitle="Cron jobs that run on your own servers. New recurring work belongs in a bot's Routines; use Move to routine on a job to bring it over.">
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
						<h2 id="sch-{n.id}" class="flex min-w-0 flex-1 items-center gap-2 text-label">
							<Icon name="server" size={15} />
							<span class="truncate">{n.name}</span>
						</h2>
						{#if n.status !== 'online'}<Badge tone="warn"><Dot state="waiting" size={6} /> {n.status === 'offline' ? 'Offline' : n.status}</Badge>{/if}
						{#if n.status === 'online'}
							<Button size="sm" variant="ghost" label="New schedule on {n.name}" onclick={() => newJob(n.id)}><Icon name="plus" size={14} /> Add</Button>
						{/if}
					</div>
					{#if n.status === 'online'}
						{#if loaders[n.id]}<ScheduleJobList node={n} jobs={loaders[n.id]!} onedit={(j) => edit(n.id, j)} />{/if}
					{:else}
						{@const list = cached.filter((s) => s.node_id === n.id)}
						<p class="mb-3 text-sm text-muted">This server is offline. Jobs keep running on it; you can change them once it is back.</p>
						{#if list.length === 0}
							<p class="rounded-card border border-dashed border-border px-4 py-5 text-sm text-subtle">No schedules known for this server.</p>
						{:else}
							<ul class="space-y-2" aria-label="Last known schedules on {n.name}">
								{#each list as s (s.id)}
									<li class="rounded-card border border-border bg-surface p-4" data-testid="schedule-cached-row">
										<div class="flex flex-wrap items-center gap-2">
											<p class="min-w-0 truncate text-label {s.enabled ? '' : 'text-muted'}">{s.name}</p>
											{#if s.enabled}
												<Badge tone="ok"><Dot state="done" size={6} /> Active</Badge>
											{:else}
												<Badge><Dot state="idle" size={6} /> Paused</Badge>
											{/if}
										</div>
										<p class="mt-1 text-sm text-fg-2">{nextRunText(s.enabled, s.next_run)}</p>
										<div class="mt-3 grid gap-1.5 border-t border-border pt-3 text-sm">
											<p class="text-muted">{lastRunText(s.last_status, null)}</p>
											<p class="flex items-center gap-2 text-muted">
												<span class="text-subtle"><Icon name="chat" size={13} /></span>
												Reports to the “Scheduled” chat for {n.name}
											</p>
											<p class="flex items-center gap-2 text-subtle">
												<Icon name="clock" size={13} />
												<code class="font-mono text-xs" style="letter-spacing:0">{s.cron}</code>
											</p>
										</div>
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
