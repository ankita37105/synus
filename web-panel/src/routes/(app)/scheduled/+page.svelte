<script lang="ts">
	import { onMount } from 'svelte';
	import { api, type Schedule } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { until } from '$lib/util/time';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Button from '$lib/components/Button.svelte';

	let schedules = $state<Schedule[]>([]);
	let loading = $state(true);

	onMount(async () => {
		try {
			schedules = await api.schedules();
		} catch (e) {
			toast.err(e);
		} finally {
			loading = false;
		}
	});

	async function toggle(s: Schedule) {
		const next = !s.enabled;
		schedules = schedules.map((x) => (x.id === s.id ? { ...x, enabled: next } : x));
		try {
			await api.setSchedule(s.id, next);
			schedules = await api.schedules();
		} catch (e) {
			schedules = schedules.map((x) => (x.id === s.id ? { ...x, enabled: !next } : x));
			toast.err(e);
		}
	}
	const nodeName = (id: string) => app.nodes.find((n) => n.id === id)?.name ?? 'Unknown server';
</script>

<svelte:head><title>Scheduled · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader title="Scheduled" subtitle="Recurring jobs your agent runs on its own." />

	{#if loading}
		<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
	{:else if schedules.length === 0}
		<EmptyState icon="clock" title="Nothing scheduled" body="Ask your agent in chat, for example “every night at 2am, back up my projects folder”.">
			<Button href="/chat" variant="secondary" size="sm">New chat</Button>
		</EmptyState>
	{:else}
		<ul class="divide-y divide-border border-y border-border">
			{#each schedules as s (s.id)}
				<li class="rise flex items-center gap-4 py-4">
					<div class="min-w-0 flex-1">
						<p class="truncate text-base {s.enabled ? '' : 'text-muted'}">{s.name}</p>
						<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-sm text-subtle">
							<code class="font-mono text-xs" style="letter-spacing:0">{s.cron}</code>
							<span aria-hidden="true">·</span>
							<span>{nodeName(s.node_id)}</span>
							<span aria-hidden="true">·</span>
							<span>{s.enabled ? `Next ${until(s.next_run)}` : 'Disabled'}</span>
							{#if s.last_status}<span aria-hidden="true">·</span><span>Last run: {s.last_status}</span>{/if}
						</p>
					</div>
					<button
						type="button"
						role="switch"
						aria-checked={s.enabled}
						aria-label="{s.enabled ? 'Disable' : 'Enable'} {s.name}"
						class="pressable relative h-6 w-10 shrink-0 rounded-full border border-border-strong {s.enabled ? 'bg-inverse' : 'bg-raised'}"
						onclick={() => toggle(s)}
					>
						<span class="absolute top-[3px] h-4 w-4 rounded-full transition-all duration-150 {s.enabled ? 'left-[19px] bg-on-inverse' : 'left-[3px] bg-subtle'}"></span>
					</button>
				</li>
			{/each}
		</ul>
	{/if}
</div>
