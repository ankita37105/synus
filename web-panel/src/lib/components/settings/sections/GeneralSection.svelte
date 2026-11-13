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

	async function logout() {
		await app.signOut();
		await goto('/', { replaceState: true });
	}
</script>

<div class="mb-10 empty:hidden"><SetupChecklist /></div>

<section aria-labelledby="gen-profile">
	<h3 id="gen-profile" class="mb-5 text-label">Profile</h3>
	<dl class="divide-y divide-border border-y border-border text-base">
		<div class="flex justify-between gap-4 py-3.5"><dt class="text-muted">Name</dt><dd>{app.user?.name}</dd></div>
		<div class="flex justify-between gap-4 py-3.5"><dt class="text-muted">Email</dt><dd class="truncate">{app.user?.email}</dd></div>
	</dl>
</section>

<section class="mt-12" aria-labelledby="gen-theme">
	<h3 id="gen-theme" class="mb-5 text-label">Appearance</h3>
	<Segmented
		label="Theme"
		value={theme.value}
		onchange={(v) => theme.set(v)}
		options={[
			{ value: 'dark', label: 'Dark' },
			{ value: 'light', label: 'Light' }
		]}
	/>
</section>

<section class="mt-12" aria-labelledby="gen-agent">
	<h3 id="gen-agent" class="mb-5 text-label">Your agent</h3>
	{#key app.agent.name + app.agent.avatar.shape + app.agent.avatar.color}
		<AgentIdentityForm submitLabel="Save changes" />
	{/key}
</section>

<section class="mt-12" aria-labelledby="pw-h">
	<h3 id="pw-h" class="mb-5 text-label">Password</h3>
	<ChangePasswordForm />
</section>

<section class="mt-12 flex flex-wrap items-center gap-3 border-t border-border pt-8">
	<Button variant="secondary" onclick={logout}><Icon name="logout" size={16} /> Log out</Button>
	<button type="button" class="pressable text-sm text-muted hover:text-fg hover:underline" onclick={() => openSettings('advanced')}>Delete account</button>
</section>
