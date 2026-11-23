<script lang="ts">
	// Private Vault: logins, API keys, notes and saved sessions that only the user (and the servers they pick) can read.
	import { onMount } from 'svelte';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../../Button.svelte';
	import Spinner from '../../Spinner.svelte';
	import HonestCopy from '../../vault/HonestCopy.svelte';
	import ReverifyCard from '../../vault/ReverifyCard.svelte';
	import SetupWizard from '../../vault/SetupWizard.svelte';
	import InboxWaitingBanner from '../../vault/InboxWaitingBanner.svelte';
	import UnlockCard from '../../vault/UnlockCard.svelte';
	import VaultOpen from '../../vault/VaultOpen.svelte';

	onMount(() => {
		// The emailed "cancel recovery" link lands here; it works whether or not the vault is open.
		void vault.consumeCancelLink();
		void vault.refresh();
	});
</script>

<div data-testid="vault-section" data-vault-status={vault.status}>
	{#if vault.cancelBanner}
		<div class="mb-6 flex items-center gap-3 rounded-card border px-4 py-3 text-sm {vault.cancelBanner.kind === 'ok' ? 'border-border-strong text-fg' : 'border-danger text-danger'}" role={vault.cancelBanner.kind === 'ok' ? 'status' : 'alert'} data-testid="cancel-recovery-banner">
			<p class="flex-1">{vault.cancelBanner.text}</p>
			<Button size="sm" variant="ghost" onclick={() => (vault.cancelBanner = null)} label="Dismiss">Dismiss</Button>
		</div>
	{/if}
	{#if vault.status === 'loading'}
		<div class="flex py-6 text-subtle"><Spinner size={18} /></div>
	{:else if vault.status === 'error'}
		<p class="text-sm text-danger" role="alert">{vault.error || 'Could not load your vault.'}</p>
		<div class="mt-3"><Button size="sm" onclick={() => vault.refresh()}>Try again</Button></div>
	{:else if vault.wizard || vault.status === 'not_setup'}
		<SetupWizard />
	{:else if vault.status === 'reverify'}
		<ReverifyCard />
	{:else if vault.status === 'open'}
		<VaultOpen />
		<div class="mt-8 border-t border-border pt-8"><HonestCopy /></div>
	{:else}
		<InboxWaitingBanner />
		<UnlockCard />
		<div class="mt-8 border-t border-border pt-8"><HonestCopy /></div>
	{/if}
</div>
