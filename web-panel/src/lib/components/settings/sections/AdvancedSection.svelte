<script lang="ts">
	import DeleteAccount from '../../DeleteAccount.svelte';
	import SettingsSection from '../SettingsSection.svelte';
</script>

<SettingsSection id="adv-export" title="Export your data" description="Download your chats, projects and settings.">
	<p class="meta">Coming soon</p>
</SettingsSection>

<SettingsSection id="danger-h" testid="danger-zone" tone="danger" title="Delete account" description="Removes your account for good.">
	<DeleteAccount />
</SettingsSection>
