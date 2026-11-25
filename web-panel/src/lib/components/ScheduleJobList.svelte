<script lang="ts">
	// Scheduled jobs on one online server, one card each: name, next run in plain words, the last
	// result, and which chat the results go to. Pause/resume, run now, edit, delete and past runs.
	import { agentApi, api, scheduleText, type AgentJob, type AgentJobRun } from '$lib/api';
	import type { SynusNode } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { bots } from '$lib/state/bots.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import AgentNotice from '$lib/components/agent/AgentNotice.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import type { Loader } from '$lib/components/agent/load.svelte';
	import { lastRunText, lastRunTone, nextRunText } from './ScheduleTime';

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

	// the server's own "Scheduled" chat, where runs land when the job has no origin chat
	const scheduledThread = $derived(app.threads.find((t) => t.node_id === node.id && t.title === 'Scheduled'));

	/** Where this job's results are posted: the chat it was made in, a gateway, or the Scheduled chat. */
	function reportsTo(j: AgentJob): { text: string; href?: string } {
		const origin = (j as AgentJob & { synus_origin_thread?: string | null }).synus_origin_thread;
		if (origin) {
			const t = app.threads.find((x) => x.id === origin);
			return { text: t ? `Reports to “${t.title || 'Untitled chat'}”` : 'Reports to the chat it was made in', href: `/chat/${origin}` };
		}
		const d = (j.deliver ?? '').trim();
		const via = d.split(':')[0]!.toLowerCase();
		if (via && !['origin', 'local', 'synus'].includes(via)) return { text: `Reports to ${via[0]!.toUpperCase()}${via.slice(1)}` };
		return {
			text: `Reports to the “Scheduled” chat for ${node.name}`,
			href: scheduledThread ? `/chat/${scheduledThread.id}` : undefined
		};
	}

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

	/** the job waiting for a bot to be picked; the pick defaults to the default bot */
	let moving = $state<AgentJob | null>(null);
	let moveBot = $state('');
	function askMove(j: AgentJob) {
		moving = j;
		moveBot = bots.default?.id ?? bots.active[0]?.id ?? '';
	}

	async function moveToRoutine(j: AgentJob, botId: string) {
		busy = j.id;
		moving = null;
		try {
			await api.moveJobToRoutine(node.id, j.id, botId || undefined);
			replace({ ...j, enabled: false, state: 'paused', next_run_at: null });
			toast.ok(`Moved “${j.name}” to a routine. It is paused here.`);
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
	<p class="rounded-card border border-dashed border-border px-4 py-5 text-sm text-subtle">Nothing scheduled on this server.</p>
{:else}
	<ul class="space-y-2" aria-label="Scheduled on {node.name}">
		{#each jobs.data ?? [] as j (j.id)}
			{@const r = runs[j.id]}
			{@const dest = reportsTo(j)}
			{@const running = j.state === 'running'}
			<li
				class="rise rounded-card border border-border bg-surface p-4 transition-colors duration-fast ease-out hover:border-border-strong"
				data-testid="job-row"
				data-name={j.name}
			>
				<div class="flex items-start gap-3">
					<div class="min-w-0 flex-1">
						<div class="flex flex-wrap items-center gap-2">
							<p class="min-w-0 truncate text-label {j.enabled ? '' : 'text-muted'}">{j.name}</p>
							{#if running}
								<Badge><Dot state="running" size={6} /> Running</Badge>
							{:else if j.enabled}
								<Badge tone="ok"><Dot state="done" size={6} /> Active</Badge>
							{:else}
								<Badge><Dot state="idle" size={6} /> Paused</Badge>
							{/if}
						</div>
						<p class="mt-1 text-sm text-fg-2" data-testid="job-next">{nextRunText(j.enabled, j.next_run_at)}</p>
					</div>
					<Switch checked={j.enabled} label="{j.enabled ? 'Pause' : 'Resume'} {j.name}" disabled={busy === j.id} onchange={(v) => toggle(j, v)} />
				</div>

				<dl class="mt-3 grid gap-1.5 border-t border-border pt-3 text-sm">
					<div class="flex min-w-0 items-center gap-2">
						<dt class="sr-only">Last result</dt>
						<span class="shrink-0"><Dot state={lastRunTone(j.last_status) === 'ok' ? 'done' : lastRunTone(j.last_status) === 'err' ? 'error' : 'idle'} size={6} /></span>
						<dd class="min-w-0 truncate {lastRunTone(j.last_status) === 'err' ? 'text-danger' : 'text-muted'}" data-testid="job-last">
							{lastRunText(j.last_status, j.last_run_at, j.last_error)}
						</dd>
					</div>
					<div class="flex min-w-0 items-center gap-2 text-muted">
						<dt class="sr-only">Results go to</dt>
						<span class="shrink-0 text-subtle"><Icon name="chat" size={13} /></span>
						<dd class="min-w-0 truncate" data-testid="job-reports">
							{#if dest.href}<a class="hover:text-fg hover:underline" href={dest.href}>{dest.text}</a>{:else}{dest.text}{/if}
						</dd>
					</div>
					<div class="flex min-w-0 items-center gap-2 text-subtle">
						<dt class="sr-only">Schedule</dt>
						<span class="shrink-0"><Icon name="clock" size={13} /></span>
						<dd class="meta truncate"><code class="font-mono text-xs" style="letter-spacing:0">{scheduleText(j)}</code></dd>
					</div>
				</dl>

				<div class="-mx-1.5 mt-2 flex flex-wrap gap-1">
					<Button size="sm" variant="ghost" label="Run {j.name} now" loading={busy === j.id} onclick={() => runNow(j)}>Run now</Button>
					<Button size="sm" variant="ghost" label="Edit {j.name}" onclick={() => onedit(j)}>Edit</Button>
					<button
						type="button"
						class="pressable h-8 rounded-full px-3 text-sm font-medium text-muted hover:bg-hover hover:text-fg"
						aria-expanded={open === j.id}
						aria-label="History of {j.name}"
						onclick={() => toggleHistory(j)}>History</button
					>
					<Button size="sm" variant="ghost" label="Move {j.name} to a routine" onclick={() => askMove(j)}>Move to routine</Button>
					<Button size="sm" variant="ghost" label="Delete {j.name}" onclick={() => (deleting = j)}>Delete</Button>
				</div>
				{#if open === j.id}
					<div class="mt-2 rounded-ctl border border-border bg-bg px-3 py-2.5" data-testid="job-history">
						{#if r === 'loading'}
							<Spinner size={14} />
						{:else if r === 'error'}
							<p class="text-sm text-subtle">History is not available on this server yet.</p>
						{:else if r && r.length > 0}
							<ul class="space-y-2">
								{#each r as run (run.id)}
									<li class="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm" data-testid="job-run" data-status={run.status}>
										<Badge tone={run.status === 'ok' ? 'ok' : run.status === 'running' ? 'warn' : 'err'}>
											{run.status === 'ok' ? 'Done' : run.status === 'running' ? 'Running' : 'Failed'}
										</Badge>
										<span class="meta">{ago(run.started_at)}</span>
										{#if run.error}<span class="min-w-0 text-danger">{run.error}</span>{:else if run.preview}<span class="min-w-0 truncate text-muted">{run.preview}</span>{/if}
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

<Modal open={!!moving} title="Move to a routine" description="The job is switched off on {node.name} and runs as a routine of the bot you pick." width="max-w-md" onclose={() => (moving = null)}>
	<div class="flex flex-col gap-1.5" data-testid="move-routine-form">
		<label for="move-routine-bot" class="text-label text-fg">Which bot should run it?</label>
		<select
			id="move-routine-bot"
			class="h-9 rounded-ctl border border-input-border bg-bg px-2 text-sm text-fg"
			bind:value={moveBot}
			data-testid="move-routine-bot"
		>
			{#each bots.active as b (b.id)}<option value={b.id}>{b.name}</option>{/each}
		</select>
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (moving = null)}>Cancel</Button>
		<Button variant="primary" onclick={() => moving && moveToRoutine(moving, moveBot)}>Move to routine</Button>
	{/snippet}
</Modal>

<ConfirmModal
	open={!!deleting}
	title="Delete “{deleting?.name ?? ''}”?"
	body="It stops running on {node.name}. Past results stay in chat."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
