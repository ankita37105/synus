<script lang="ts">
	// "Activity": the credential-use log. Every time a connector's access is used (by one of your servers,
	// or by your cloud agent) the key service writes a row, shown as one plain sentence.
	import { onMount } from 'svelte';
	import { connectorsApi, errMessage, type Connector, type ConnectorUse } from '$lib/api';
	import { describeUse } from '$lib/util/connectors';
	import Button from '../Button.svelte';
	import EmptyState from '../EmptyState.svelte';
	import Spinner from '../Spinner.svelte';

	interface Props {
		connectors: Connector[];
	}
	let { connectors }: Props = $props();

	let loading = $state(true);
	let error = $state('');
	let rows = $state<ConnectorUse[]>([]);
	let filter = $state('');

	async function load() {
		loading = true;
		try {
			rows = await connectorsApi.activity(filter || undefined, 100);
			error = '';
		} catch (e) {
			error = errMessage(e);
		} finally {
			loading = false;
		}
	}
	onMount(load);
</script>

<section data-testid="connector-activity">
	<div class="mb-4 flex flex-wrap items-end justify-between gap-3">
		<div>
			<h2 class="text-label">Activity</h2>
			<p class="mt-1 max-w-xl text-sm text-muted">
				Every time a connector is used, Synus writes it down here: which server (or your cloud agent), which tool, and when. Kept for 90 days.
			</p>
		</div>
		<div class="flex items-center gap-2">
			<label class="sr-only" for="activity-filter">Show activity for</label>
			<select
				id="activity-filter"
				class="h-8 rounded-ctl border border-[var(--input-border)] bg-surface px-2 text-sm hover:border-[var(--input-border-hover)] focus:border-accent"
				bind:value={filter}
				onchange={load}
			>
				<option value="">All connectors</option>
				{#each connectors as c (c.id)}
					<option value={c.id}>{c.label}</option>
				{/each}
			</select>
			<Button variant="secondary" size="sm" onclick={load}>Refresh</Button>
		</div>
	</div>

	{#if loading}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if error}
		<p class="text-sm text-danger" role="alert">{error}</p>
	{:else if rows.length === 0}
		<EmptyState icon="clock" title="Nothing used yet" body="When an agent uses one of your connectors, it shows up here." />
	{:else}
		<ul class="divide-y divide-border overflow-hidden rounded-card border border-border bg-surface" aria-label="Connector activity" data-testid="activity-list">
			{#each rows as e, i (i)}
				<li class="flex items-start gap-3 px-4 py-2.5 text-sm" data-testid="activity-row">
					<span class="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full {e.ok ? 'bg-done' : 'bg-danger'}" aria-hidden="true"></span>
					<span class="min-w-0 flex-1 text-fg">{describeUse(e)}</span>
					{#if !e.ok}<span class="shrink-0 text-xs text-danger">Failed</span>{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
