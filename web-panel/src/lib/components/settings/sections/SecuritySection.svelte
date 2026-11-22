<script lang="ts">
	import SessionsList from '../../SessionsList.svelte';
	import Icon from '../../Icon.svelte';
	import AccountProtection from '../../vault/AccountProtection.svelte';
	import RecoveryRequests from '../../vault/RecoveryRequests.svelte';
	import SecurityVault from '../../vault/SecurityVault.svelte';
	import SettingsSection from '../SettingsSection.svelte';
</script>

<SettingsSection id="sessions-h" title="Active sessions" description="Devices signed in to your account. Revoke any you don’t recognise.">
	<SessionsList />
</SettingsSection>

<RecoveryRequests />

<SecurityVault />

<AccountProtection />

<SettingsSection id="sec-privacy" title="Privacy" description="What Synus can and can’t see.">
	<p class="flex max-w-xl items-start gap-2.5 text-sm text-muted">
		<Icon name="lock" size={15} class="mt-[3px] shrink-0 text-subtle" />
		Model keys and website logins are encrypted in your browser to your server’s public key. Synus keeps only the ciphertext until your server confirms it, then deletes it. Nothing secret stays in this browser.
	</p>
</SettingsSection>
