<script lang="ts">
	import { onMount } from 'svelte';
	import ServersPanel from '../../ServersPanel.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import SettingsSection from '../SettingsSection.svelte';
	import SettingsRow from '../SettingsRow.svelte';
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

<SettingsSection id="srv-updates" title="Updates" description="Keep the Synus agent on your servers current.">
	<div class="border-y border-border">
		<SettingsRow label="Update my servers automatically" hint="Never while a server is working on something.">
			{#snippet below()}
				{#if error}<p class="mt-1 text-sm text-danger" role="alert">{error}</p>{/if}
			{/snippet}
			<Switch checked={auto} label="Update my servers automatically" disabled={!loaded || busy} onchange={change} />
		</SettingsRow>
	</div>
</SettingsSection>

<SettingsSection
	id="srv-fleet"
	testid="fleet-intro"
	title="Many servers at once"
	description="Tag servers (like “web” or “eu”) and your bot can run one job on all of them in parallel, then report back in one chat."
>
	<p class="max-w-xl text-sm text-muted">
		If a server drops offline mid-way, its part moves once to another server with the same tag. Tasks that need the same site or database wait for each other.
	</p>
	{#if claims.length}
		<p class="meta mt-5 mb-1">In use now</p>
		<ul class="divide-y divide-border border-y border-border text-sm" data-testid="fleet-claims" aria-label="Resources in use">
			{#each claims as c (c.resource)}
				<li class="flex items-center justify-between gap-3 py-2.5">
					<span class="min-w-0 truncate font-mono text-xs" style="letter-spacing:0">{c.resource}</span>
					<span class="shrink-0 text-xs text-subtle">in use by {c.label || 'a task'}</span>
				</li>
			{/each}
		</ul>
	{/if}
</SettingsSection>

<div class="settings-block"><ServersPanel embedded /></div>
