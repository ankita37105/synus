<script lang="ts">
	// Active sessions (devices that are logged in) with revoke.
	import { onMount } from 'svelte';
	import { api, errMessage, type SessionInfo } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import { describeUserAgent } from '$lib/util/ua';
	import Button from './Button.svelte';
	import Spinner from './Spinner.svelte';

	let list = $state<SessionInfo[] | null>(null);
	let error = $state('');
	let revoking = $state<string | null>(null);

	async function load() {
		try {
			list = await api.sessions();
			error = '';
		} catch (e) {
			error = errMessage(e);
		}
	}
	onMount(() => {
		void load();
		const again = () => void load();
		window.addEventListener('synus:sessions-changed', again);
		return () => window.removeEventListener('synus:sessions-changed', again);
	});

	async function revoke(s: SessionInfo) {
		revoking = s.id;
		try {
			await api.revokeSession(s.id);
			toast.ok('Session signed out.');
			await load();
		} catch (e) {
			toast.err(e);
		} finally {
			revoking = null;
		}
	}
</script>

{#if error}
	<p class="text-sm text-danger" role="alert">{error}</p>
{:else if !list}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else}
	<ul class="divide-y divide-border border-y border-border" aria-label="Active sessions">
		{#each list as s (s.id)}
			<li class="flex items-center gap-3 py-3.5" data-testid="session-row">
				<div class="min-w-0 flex-1">
					<p class="truncate text-label">
						{describeUserAgent(s.user_agent)}
						{#if s.current}<span class="ml-2 rounded-full border border-border px-2 py-px text-xs font-medium text-muted">This device</span>{/if}
					</p>
					<p class="text-sm text-subtle">
						{s.current ? 'Active now' : `Last active ${ago(s.last_seen_at ?? s.created_at)}`}
					</p>
				</div>
				{#if !s.current}
					<Button
						variant="ghost"
						size="sm"
						loading={revoking === s.id}
						label="Revoke session on {describeUserAgent(s.user_agent)}"
						onclick={() => revoke(s)}>Revoke</Button
					>
				{/if}
			</li>
		{/each}
	</ul>
{/if}
