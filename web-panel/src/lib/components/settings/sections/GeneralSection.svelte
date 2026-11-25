<script lang="ts">
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { openSettings } from '$lib/state/settings.svelte';
	import Button from '../../Button.svelte';
	import Segmented from '../../Segmented.svelte';
	import AgentIdentityForm from '../../AgentIdentityForm.svelte';
	import ChangePasswordForm from '../../ChangePasswordForm.svelte';
	import SetupChecklist from '../../SetupChecklist.svelte';
	import Icon from '../../Icon.svelte';
	import SettingsSection from '../SettingsSection.svelte';
	import SettingsRow from '../SettingsRow.svelte';
	import BriefSettings from '../../board/BriefSettings.svelte';

	async function logout() {
		await app.signOut();
		await goto('/', { replaceState: true });
	}
</script>

<div class="empty:hidden"><SetupChecklist /></div>

<SettingsSection id="gen-profile" title="Profile" description="How you appear in Synus.">
	<dl class="divide-y divide-border border-y border-border text-base">
		<div class="flex items-center justify-between gap-6 py-3.5"><dt class="text-muted">Name</dt><dd class="min-w-0 truncate">{app.user?.name}</dd></div>
		<div class="flex items-center justify-between gap-6 py-3.5"><dt class="text-muted">Email</dt><dd class="min-w-0 truncate">{app.user?.email}</dd></div>
	</dl>
</SettingsSection>

<SettingsSection id="gen-theme" title="Appearance" description="Pick a look for this browser.">
	<div class="border-y border-border">
		<SettingsRow label="Theme">
			<Segmented
				label="Theme"
				size="sm"
				value={theme.value}
				onchange={(v) => theme.set(v)}
				options={[
					{ value: 'dark', label: 'Dark' },
					{ value: 'light', label: 'Light' }
				]}
			/>
		</SettingsRow>
	</div>
</SettingsSection>

<SettingsSection id="gen-brief" title="Daily brief" description="A short summary of what your bots did, sent once a day.">
	<div class="border-y border-border py-3.5"><BriefSettings /></div>
</SettingsSection>

<SettingsSection id="gen-agent" title="Your bot" description="Its name and avatar, shown in chats.">
	{#key app.agent.name + app.agent.avatar.shape + app.agent.avatar.color}
		<AgentIdentityForm submitLabel="Save changes" />
	{/key}
</SettingsSection>

<SettingsSection id="pw-h" title="Password" description="Changing it signs out your other devices.">
	<ChangePasswordForm />
</SettingsSection>

<SettingsSection id="gen-session" title="Sign out">
	<div class="divide-y divide-border border-y border-border">
		<SettingsRow label="Log out of this browser">
			<Button variant="secondary" size="sm" onclick={logout}><Icon name="logout" size={14} /> Log out</Button>
		</SettingsRow>
		<SettingsRow label="Delete your account" hint="Lives under Advanced.">
			<Button variant="ghost" size="sm" onclick={() => openSettings('advanced')}>Delete account</Button>
		</SettingsRow>
	</div>
</SettingsSection>
