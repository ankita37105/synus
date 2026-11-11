<script lang="ts">
	import { api } from '$lib/api';
	import type { Task } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ago, duration, ms } from '$lib/util/time';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Button from '$lib/components/Button.svelte';
	import ApprovalCard from '$lib/components/ApprovalCard.svelte';

	type Tab = 'running' | 'waiting' | 'done' | 'failed';
	let tab = $state<Tab>('running');

	const all = $derived(Object.values(live.tasks).sort((a, b) => ms(b.started_at) - ms(a.started_at)));
	const bucket = (t: Task): Tab =>
		t.status === 'running' || t.status === 'queued'
			? 'running'
			: t.status === 'waiting'
				? 'waiting'
				: t.status === 'done'
					? 'done'
					: 'failed';
	const counts = $derived({
		running: all.filter((t) => bucket(t) === 'running').length,
		waiting: all.filter((t) => bucket(t) === 'waiting').length,
		done: all.filter((t) => bucket(t) === 'done').length,
		failed: all.filter((t) => bucket(t) === 'failed').length
	});
	const shown = $derived(all.filter((t) => bucket(t) === tab));

	// Land on the most useful tab once on first data.
	let picked = false;
	$effect(() => {
		if (picked || !app.dataLoaded) return;
		picked = true;
		if (counts.waiting) tab = 'waiting';
		else if (!counts.running && counts.done) tab = 'done';
	});

	const nodeName = (id: string) => app.nodes.find((n) => n.id === id)?.name ?? 'Unknown server';
	const dotState = (t: Task) =>
		t.status === 'waiting' ? 'waiting' : t.status === 'done' ? 'done' : t.status === 'failed' || t.status === 'stopped' ? 'error' : 'running';
	const statusLabel: Record<Task['status'], string> = {
		queued: 'Queued',
		running: 'Running',
		waiting: 'Waiting for you',
		done: 'Done',
		failed: 'Failed',
		stopped: 'Stopped'
	};

	async function stop(t: Task) {
		try {
			await api.stopTask(t.id);
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<svelte:head><title>Activity · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader title="Activity" subtitle="Everything your agent is doing across your servers." />

	<Segmented
		label="Filter tasks"
		value={tab}
		onchange={(v) => (tab = v)}
		options={[
			{ value: 'running', label: 'Running', count: counts.running },
			{ value: 'waiting', label: 'Waiting for you', count: counts.waiting },
			{ value: 'done', label: 'Done', count: counts.done },
			{ value: 'failed', label: 'Failed', count: counts.failed }
		]}
	/>

	<ul class="mt-6 divide-y divide-border border-y border-border">
		{#each shown as t (t.id)}
			{@const pending = live.pendingApprovals(t.id)}
			<li class="rise py-4">
				<div class="flex items-start gap-3.5">
					<span class="mt-2"><Dot state={dotState(t)} /></span>
					<div class="min-w-0 flex-1">
						<a href="/chat/{t.thread_id}" class="block truncate text-base hover:underline">{t.title}</a>
						<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-sm text-subtle">
							<span>{statusLabel[t.status]}</span>
							{#if t.parent_task_id}<span aria-hidden="true">·</span><span>delegated</span>{/if}
							<span aria-hidden="true">·</span>
							<span>{nodeName(t.node_id)}</span>
							<span aria-hidden="true">·</span>
							<span>{t.steps_done} {t.steps_done === 1 ? 'step' : 'steps'}</span>
							<span aria-hidden="true">·</span>
							<span>{t.finished_at ? `took ${duration(ms(t.finished_at) - ms(t.started_at))}, ` : ''}{ago(t.started_at)}</span>
						</p>
						{#if t.status === 'failed' && t.error}<p class="mt-1 text-sm text-danger">{t.error}</p>{/if}
					</div>
					<div class="flex shrink-0 gap-1.5">
						{#if t.status === 'waiting'}
							<Button variant="secondary" size="sm" href="/chat/{t.thread_id}" label="Respond to {t.title}">Respond</Button>
						{/if}
						{#if t.status === 'running' || t.status === 'queued' || t.status === 'waiting'}
							<Button variant="ghost" size="sm" label="Stop {t.title}" onclick={() => stop(t)}>Stop</Button>
						{:else}
							<Button variant="ghost" size="sm" href="/chat/{t.thread_id}" label="Open {t.title}">Open</Button>
						{/if}
					</div>
				</div>
				{#if pending.length}
					<div class="ml-[26px] mt-3 space-y-2">
						{#each pending as a (a.approval_id)}<ApprovalCard taskId={t.id} approval={a} compact />{/each}
					</div>
				{/if}
			</li>
		{:else}
			<li>
				<EmptyState
					icon="activity"
					title={tab === 'running' ? 'Nothing running right now' : tab === 'waiting' ? 'Nothing is waiting for you' : tab === 'done' ? 'No finished tasks yet' : 'No failed tasks'}
					body={tab === 'running' ? 'Start a chat and give your agent something to do.' : undefined}
				>
					{#if tab === 'running'}<Button href="/chat" variant="secondary" size="sm">New chat</Button>{/if}
				</EmptyState>
			</li>
		{/each}
	</ul>
</div>
