<script lang="ts">
	// Shown on the locked vault view: sealed items from the user's servers (agent-created logins) are waiting in the
	// inbox. Counts rows only; they turn into vault items when the vault is unlocked (processInbox).
	import { onMount } from 'svelte';
	import { inboxBannerText, inboxCount } from '$lib/vault/inbox-count';

	let count = $state(0);

	onMount(() => {
		let alive = true;
		void inboxCount().then((n) => {
			if (alive) count = n;
		});
		return () => {
			alive = false;
		};
	});
</script>

{#if count > 0}
	<p class="mb-4 rounded-card border border-border-strong px-4 py-3 text-sm text-fg" role="status" data-testid="vault-inbox-waiting">
		{inboxBannerText(count)}
	</p>
{/if}
