<script lang="ts">
	import SessionsList from '../../SessionsList.svelte';
	import Icon from '../../Icon.svelte';
	import AccountProtection from '../../vault/AccountProtection.svelte';
	import RecoveryRequests from '../../vault/RecoveryRequests.svelte';
	import SecurityVault from '../../vault/SecurityVault.svelte';
</script>

<section aria-labelledby="sessions-h">
	<h3 id="sessions-h" class="mb-1 text-label">Active sessions</h3>
	<p class="mb-4 text-sm text-muted">Devices that are logged in to your account. Revoke any you don’t recognise.</p>
	<SessionsList />
</section>

<RecoveryRequests />

<div class="mt-12"><SecurityVault /></div>

<AccountProtection />

<section class="mt-12" aria-labelledby="sec-privacy">
	<h3 id="sec-privacy" class="mb-3 text-label">Privacy</h3>
	<p class="flex max-w-xl items-start gap-2.5 text-sm text-muted">
		<Icon name="lock" size={15} class="mt-[3px] text-subtle" />
		Model keys and website logins are encrypted in your browser to your server’s public key. Synus stores only the ciphertext until your server confirms it, then deletes it. Nothing secret is kept in this browser.
	</p>
</section>
