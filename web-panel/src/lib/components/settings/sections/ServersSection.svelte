<script lang="ts">
	import { onMount } from 'svelte';
	import ServersPanel from '../../ServersPanel.svelte';
	import Switch from '../../agent/Switch.svelte';
	import { api, settingsApi } from '$lib/api';
	import type { FleetClaim } from '$lib/api/types';

	// resources the agent's parallel tasks hold right now (they always expire by themselves)
	let claims = $state<FleetClaim[]>([]);
	onMount(async () => {
		try {
			claims = await api.fleetClaims();
		} catch {
			// older hub: nothing to show
		}
	});

	let auto = $state(true);
	let loaded = $state(false);
	let busy = $state(false);
	let error = $state('');

	onMount(async () => {
		try {
			auto = (await settingsApi.get()).auto_update_servers;
		} catch {
			// keep the default; the switch stays usable
		}
		loaded = true;
	});

	async function change(next: boolean) {
		const prev = auto;
		auto = next;
		busy = true;
		error = '';
		try {
			auto = (await settingsApi.patch({ auto_update_servers: next })).auto_update_servers;
		} catch (e) {
			auto = prev;
			error = e instanceof Error ? e.message : 'Could not save the setting.';
		} finally {
			busy = false;
		}
	}
</script>

<div class="mb-6 flex items-start justify-between gap-4 rounded-lg border border-border p-4">
	<div class="min-w-0">
		<p class="text-sm font-medium">Update my servers automatically</p>
		<p class="mt-0.5 text-sm text-muted">Servers update themselves when a new version is out, never while they are working on something.</p>
		{#if error}<p class="mt-1 text-sm text-danger" role="alert">{error}</p>{/if}
	</div>
	<Switch checked={auto} label="Update my servers automatically" disabled={!loaded || busy} onchange={change} />
</div>

<div class="mb-6 rounded-lg border border-border p-4" data-testid="fleet-intro">
	<p class="text-sm font-medium">Working on many servers at once</p>
	<p class="mt-0.5 text-sm text-muted">
		Give each server tags (like “web” or “eu”) and the agent can do the same job on all of them in parallel, then bring the results back to one chat.
		If a server drops offline mid-way, its part moves once to another server with the same tag. Tasks that need the same site or database wait for each other.
	</p>
	{#if claims.length}
		<ul class="mt-3 space-y-1 text-sm" data-testid="fleet-claims" aria-label="Resources in use">
			{#each claims as c (c.resource)}
				<li class="flex items-center justify-between gap-3">
					<span class="min-w-0 truncate font-mono text-xs" style="letter-spacing:0">{c.resource}</span>
					<span class="shrink-0 text-xs text-subtle">in use by {c.label || 'a task'}</span>
				</li>
			{/each}
		</ul>
	{/if}
</div>

<ServersPanel embedded />
