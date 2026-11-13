<script lang="ts">
	// Scheduled jobs on one online server: pause/resume, run now, edit, delete and past runs.
	import { agentApi, scheduleText, type AgentJob, type AgentJobRun } from '$lib/api';
	import type { SynusNode } from '$lib/api/types';
	import { toast } from '$lib/state/toast.svelte';
	import { ago, until } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import Switch from './Switch.svelte';
	import type { Loader } from './load.svelte';

	interface Props {
		node: SynusNode;
		jobs: Loader<AgentJob[]>;
		onedit: (job: AgentJob) => void;
	}
	let { node, jobs, onedit }: Props = $props();

	let busy = $state<string | null>(null);
	let deleting = $state<AgentJob | null>(null);
	let open = $state<string | null>(null);
	let runs = $state<Record<string, AgentJobRun[] | 'loading' | 'error'>>({});

	function replace(j: AgentJob) {
		jobs.data = (jobs.data ?? []).map((x) => (x.id === j.id ? j : x));
	}

	async function toggle(j: AgentJob, on: boolean) {
		busy = j.id;
		try {
			replace(on ? await agentApi.resumeJob(node.id, j.id) : await agentApi.pauseJob(node.id, j.id));
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}

	async function loadRuns(id: string) {
		runs[id] = 'loading';
		try {
			runs[id] = await agentApi.jobRuns(node.id, id);
		} catch {
			runs[id] = 'error';
		}
	}

	async function runNow(j: AgentJob) {
		busy = j.id;
		try {
			replace(await agentApi.runJob(node.id, j.id));
			toast.ok(`Started “${j.name}”. The result is posted to chat.`);
			if (open === j.id) await loadRuns(j.id);
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}

	async function toggleHistory(j: AgentJob) {
		if (open === j.id) return void (open = null);
		open = j.id;
		await loadRuns(j.id);
	}

	async function remove() {
		const j = deleting;
		if (!j) return;
		try {
			await agentApi.deleteJob(node.id, j.id);
			toast.ok(`Deleted “${j.name}”.`);
			deleting = null;
			jobs.data = (jobs.data ?? []).filter((x) => x.id !== j.id);
		} catch (e) {
			toast.err(e);
		}
	}
</script>

{#if jobs.loading && !jobs.data}
	<div class="flex justify-center py-6 text-subtle"><Spinner size={16} /></div>
{:else if jobs.error}
	<AgentNotice error={jobs.error} onretry={() => jobs.run()} />
{:else if (jobs.data ?? []).length === 0}
	<p class="py-4 text-sm text-subtle">Nothing scheduled on this server.</p>
{:else}
	<ul class="divide-y divide-border border-y border-border" aria-label="Scheduled on {node.name}">
		{#each jobs.data ?? [] as j (j.id)}
			{@const r = runs[j.id]}
			<li class="rise py-4" data-testid="job-row" data-name={j.name}>
				<div class="flex items-center gap-4">
					<div class="min-w-0 flex-1">
						<p class="truncate text-base {j.enabled ? '' : 'text-muted'}">{j.name}</p>
						<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-sm text-subtle">
							<code class="font-mono text-xs" style="letter-spacing:0">{scheduleText(j)}</code>
							<span aria-hidden="true">·</span>
							<span>{j.enabled ? (j.next_run_at ? `Next ${until(j.next_run_at)}` : 'Scheduled') : 'Paused'}</span>
							{#if j.last_status}
								<span aria-hidden="true">·</span>
								<span data-testid="job-last">Last run {j.last_run_at ? ago(j.last_run_at) : ''}: {j.last_status}</span>
							{/if}
						</p>
						{#if j.last_error}<p class="mt-0.5 text-sm text-danger">{j.last_error}</p>{/if}
					</div>
					<Switch checked={j.enabled} label="{j.enabled ? 'Pause' : 'Resume'} {j.name}" disabled={busy === j.id} onchange={(v) => toggle(j, v)} />
				</div>
				<div class="mt-2 flex flex-wrap gap-1">
					<Button size="sm" variant="ghost" label="Run {j.name} now" loading={busy === j.id} onclick={() => runNow(j)}>Run now</Button>
					<Button size="sm" variant="ghost" label="Edit {j.name}" onclick={() => onedit(j)}>Edit</Button>
					<button
						type="button"
						class="pressable h-8 rounded-md px-3 text-sm font-medium text-muted hover:bg-hover hover:text-fg"
						aria-expanded={open === j.id}
						aria-label="History of {j.name}"
						onclick={() => toggleHistory(j)}>History</button
					>
					<Button size="sm" variant="ghost" label="Delete {j.name}" onclick={() => (deleting = j)}>Delete</Button>
				</div>
				{#if open === j.id}
					<div class="mt-2 border-l-2 border-border pl-3" data-testid="job-history">
						{#if r === 'loading'}
							<Spinner size={14} />
						{:else if r === 'error'}
							<p class="text-sm text-subtle">History is not available on this server yet.</p>
						{:else if r && r.length > 0}
							<ul class="space-y-1.5">
								{#each r as run (run.id)}
									<li class="text-sm" data-testid="job-run" data-status={run.status}>
										<Badge tone={run.status === 'ok' ? 'ok' : run.status === 'running' ? 'warn' : 'err'}>
											{run.status === 'ok' ? 'Done' : run.status === 'running' ? 'Running' : 'Failed'}
										</Badge>
										<span class="text-subtle">{ago(run.started_at)}</span>
										{#if run.error}<span class="text-danger">{run.error}</span>{:else if run.preview}<span class="text-muted">{run.preview}</span>{/if}
										{#if run.thread_id}<a class="text-accent hover:underline" href="/chat/{run.thread_id}">Open in chat</a>{/if}
									</li>
								{/each}
							</ul>
						{:else}
							<p class="text-sm text-subtle">Not run yet.</p>
						{/if}
					</div>
				{/if}
			</li>
		{/each}
	</ul>
{/if}

<ConfirmModal
	open={!!deleting}
	title="Delete “{deleting?.name ?? ''}”?"
	body="It stops running on {node.name}. Past results stay in chat."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
