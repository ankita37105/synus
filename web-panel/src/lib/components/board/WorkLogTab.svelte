<script lang="ts">
	// A bot's work log: what it did, newest first, grouped by day. Each row has a kind icon, an
	// origin chip (who started it), the outcome and a one-line summary. Props: botId.
	import { untrack } from 'svelte';
	import { getWorklog, type WorkLogEntry, type WorkLogKind } from '$lib/api/board';
	import { errMessage } from '$lib/api/client';
	import Icon, { type IconName } from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Button from '$lib/components/Button.svelte';
	import { ORIGIN_LABEL, groupByDay, timeOfDay } from './boardUtil';

	interface Props {
		botId: string;
		/** entries per request */
		limit?: number;
		/** show these entries instead of loading them (design kit, tests) */
		entries?: WorkLogEntry[];
	}
	let { botId, limit = 30, entries: given }: Props = $props();

	const KIND_ICON: Record<WorkLogKind, IconName> = { task: 'bolt', routine_run: 'clock', bot_link: 'users', board: 'layers' };
	const KIND_LABEL: Record<WorkLogKind, string> = { task: 'Task', routine_run: 'Routine run', bot_link: 'Bot message', board: 'Board' };

	let fetched = $state<WorkLogEntry[]>([]);
	const entries = $derived(given ?? fetched);
	let next = $state<number | null>(null);
	let loading = $state(false);
	let loaded = $state(false);
	let error = $state('');
	let seq = 0;

	async function load(more = false) {
		const mine = ++seq;
		const id = botId;
		loading = true;
		error = '';
		try {
			const page = await getWorklog(id, { limit, ...(more && next ? { before: next } : {}) });
			if (mine !== seq) return;
			fetched = more ? [...fetched, ...page.entries.filter((e) => !fetched.some((x) => x.id === e.id))] : page.entries;
			next = page.next_before;
			loaded = true;
		} catch (e) {
			if (mine === seq) error = errMessage(e);
		} finally {
			if (mine === seq) loading = false;
		}
	}
	$effect(() => {
		void botId;
		untrack(() => {
			fetched = [];
			next = null;
			loaded = !!given;
			if (!given) void load();
		});
	});

	const groups = $derived(groupByDay(entries));
	const tone = (s: string) => (s === 'failed' ? 'text-danger' : s === 'done' ? 'text-done' : 'text-muted');
</script>

<div data-testid="worklog" data-bot-id={botId}>
	{#if error && !loaded}
		<p class="text-sm text-danger" role="alert" data-testid="worklog-error">{error}</p>
	{:else if !loaded}
		<div class="flex justify-center py-8"><Spinner size={16} /></div>
	{:else if !entries.length}
		<p class="py-8 text-center text-sm text-muted" data-testid="worklog-empty">Nothing yet. What this bot does will show up here.</p>
	{:else}
		{#each groups as g (g.day)}
			<section class="mb-4" aria-label={g.day} data-testid="worklog-day">
				<h4 class="mb-1.5 text-xs font-medium uppercase tracking-wide text-subtle">{g.day}</h4>
				<ol class="divide-y divide-border rounded-card border border-border">
					{#each g.entries as e (e.id)}
						<li class="flex items-start gap-2.5 px-3 py-2.5" data-testid="worklog-entry" data-kind={e.kind}>
							<span class="mt-0.5 shrink-0 text-muted" title={KIND_LABEL[e.kind]}><Icon name={KIND_ICON[e.kind] ?? 'activity'} size={14} /></span>
							<div class="min-w-0 flex-1">
								<p class="text-sm text-fg">{e.title}</p>
								{#if e.summary}<p class="line-clamp-2 text-sm text-muted">{e.summary}</p>{/if}
								<p class="mt-1 flex flex-wrap items-center gap-1.5 text-meta text-subtle">
									{#if e.origin}
										<span class="rounded-full bg-raised px-2 py-0.5 text-micro text-muted" data-testid="worklog-origin">{ORIGIN_LABEL[e.origin] ?? e.origin}</span>
									{/if}
									{#if e.status}<span class={tone(e.status)}>{e.status.replace('_', ' ')}</span><span aria-hidden="true">·</span>{/if}
									<span>{timeOfDay(e.at)}</span>
								</p>
							</div>
							{#if e.thread_id}
								<a href="/chat/{e.thread_id}" class="pressable inline-flex shrink-0 items-center rounded-md px-2 py-0.5 coarse:min-h-11 text-sm text-accent hover:bg-hover" aria-label="Open {e.title}">Open</a>
							{/if}
						</li>
					{/each}
				</ol>
			</section>
		{/each}
		{#if next}
			<div class="flex justify-center"><Button variant="ghost" size="sm" {loading} onclick={() => load(true)}>Show earlier</Button></div>
		{/if}
	{/if}
</div>
