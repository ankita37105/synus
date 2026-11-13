<script lang="ts">
	import { onMount } from 'svelte';
	import ServersPanel from '$lib/components/ServersPanel.svelte';
	import Switch from '$lib/components/agent/Switch.svelte';
	import { settingsApi } from '$lib/api';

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

<svelte:head><title>Servers · Synus</title></svelte:head>

<div class="mb-6 flex items-start justify-between gap-4 rounded-lg border border-border p-4">
	<div class="min-w-0">
		<p class="text-sm font-medium">Update my servers automatically</p>
		<p class="mt-0.5 text-sm text-muted">Servers update themselves when a new version is out, never while they are working on something.</p>
		{#if error}<p class="mt-1 text-sm text-danger" role="alert">{error}</p>{/if}
	</div>
	<Switch checked={auto} label="Update my servers automatically" disabled={!loaded || busy} onchange={change} />
</div>

<ServersPanel embedded />
