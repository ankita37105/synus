<script lang="ts">
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import Button from '$lib/components/Button.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import AgentIdentityForm from '$lib/components/AgentIdentityForm.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import ChangePasswordForm from '$lib/components/ChangePasswordForm.svelte';
	import SessionsList from '$lib/components/SessionsList.svelte';
	import DeleteAccount from '$lib/components/DeleteAccount.svelte';

	async function logout() {
		await app.signOut();
		await goto('/', { replaceState: true });
	}
</script>

<svelte:head><title>Account · Synus</title></svelte:head>

<section>
	<h2 class="mb-5 text-label">Profile</h2>
	<dl class="divide-y divide-border border-y border-border text-base">
		<div class="flex justify-between gap-4 py-3.5"><dt class="text-muted">Name</dt><dd>{app.user?.name}</dd></div>
		<div class="flex justify-between gap-4 py-3.5"><dt class="text-muted">Email</dt><dd class="truncate">{app.user?.email}</dd></div>
	</dl>
</section>

<section class="mt-12">
	<h2 class="mb-5 text-label">Your agent</h2>
	{#key app.agent.name + app.agent.avatar.shape + app.agent.avatar.color}
		<AgentIdentityForm submitLabel="Save changes" />
	{/key}
</section>

<section class="mt-12">
	<h2 class="mb-5 text-label">Appearance</h2>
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

<section class="mt-12" aria-labelledby="pw-h">
	<h2 id="pw-h" class="mb-5 text-label">Password</h2>
	<ChangePasswordForm />
</section>

<section class="mt-12" aria-labelledby="sessions-h">
	<h2 id="sessions-h" class="mb-1 text-label">Active sessions</h2>
	<p class="mb-4 text-sm text-muted">Devices that are logged in to your account. Revoke any you don’t recognise.</p>
	<SessionsList />
</section>

<section class="mt-12">
	<h2 class="mb-3 text-label">Privacy</h2>
	<p class="flex max-w-xl items-start gap-2.5 text-sm text-muted">
		<Icon name="lock" size={15} class="mt-[3px] text-subtle" />
		Model keys and website logins are encrypted in your browser to your server’s public key. Synus stores only the ciphertext until your server confirms it, then deletes it. Nothing secret is kept in this browser.
	</p>
</section>

<section class="mt-12 border-t border-border pt-8">
	<Button variant="secondary" onclick={logout}><Icon name="logout" size={16} /> Log out</Button>
</section>

<section class="mt-12 border-t border-border pt-8" aria-labelledby="danger-h">
	<h2 id="danger-h" class="mb-3 text-label text-danger">Delete account</h2>
	<DeleteAccount />
</section>
