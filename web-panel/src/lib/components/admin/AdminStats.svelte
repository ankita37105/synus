<script lang="ts">
	// Headline counts. Metadata only: the admin API exposes no secrets, chats or tokens.
	import { onMount } from 'svelte';
	import { api, errMessage, type AdminStats } from '$lib/api';
	import Spinner from '../Spinner.svelte';

	let stats = $state<AdminStats | null>(null);
	let error = $state('');

	onMount(async () => {
		try {
			stats = await api.adminStats();
		} catch (e) {
			error = errMessage(e);
		}
	});

	const cards = $derived(
		stats
			? [
					{ k: 'Users', v: String(stats.users), id: 'users' },
					{ k: 'Suspended', v: String(stats.suspended_users), id: 'suspended' },
					{ k: 'Servers online', v: `${stats.nodes.online} / ${stats.nodes.total}`, id: 'servers' },
					{ k: 'Tasks today', v: String(stats.tasks_today), id: 'tasks' }
				]
			: []
	);
</script>

{#if error}
	<p class="text-sm text-danger" role="alert">{error}</p>
{:else if !stats}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else}
	<dl class="grid grid-cols-2 gap-3 sm:grid-cols-4">
		{#each cards as c (c.id)}
			<div class="rounded-xl border border-border p-4" data-testid="stat-{c.id}">
				<dt class="text-sm text-muted">{c.k}</dt>
				<dd class="mt-1 text-[26px] font-semibold leading-none tracking-tighter tabular-nums">{c.v}</dd>
			</div>
		{/each}
	</dl>
	{#if stats.email_codes === false}
		<p class="mt-3 text-sm text-subtle" data-testid="email-codes-off">Email codes off — set SYNUS_SMTP_URL to turn on</p>
	{/if}
{/if}
