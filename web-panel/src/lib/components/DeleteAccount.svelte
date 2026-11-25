<script lang="ts">
	// Permanently delete the account: requires the password, then an explicit confirm.
	import { goto } from '$app/navigation';
	import { api, errMessage } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import Modal from './Modal.svelte';

	let open = $state(false);
	let password = $state('');
	let busy = $state(false);
	let error = $state('');

	function close() {
		open = false;
		password = '';
		error = '';
	}

	async function remove() {
		error = '';
		if (!password) return void (error = 'Enter your password to confirm.');
		busy = true;
		try {
			await api.deleteAccount(password);
			password = '';
			await app.signOut(false);
			await goto('/', { replaceState: true });
			toast.ok('Your account was deleted.');
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<p class="max-w-xl text-sm text-muted">
	Deletes your account, chats, servers and stored keys from Synus, and uninstalls the Synus agent from servers that are online.
	Files your bots created on your servers stay where they are. This can’t be undone.
</p>
<Button variant="danger" class="mt-4" onclick={() => (open = true)}>Delete account…</Button>

<Modal
	{open}
	title="Delete your account?"
	description="Everything tied to this account is permanently removed."
	width="max-w-md"
	onclose={close}
>
	<form
		class="space-y-4 pb-2"
		onsubmit={(e) => {
			e.preventDefault();
			void remove();
		}}
		autocomplete="off"
	>
		<Input label="Type your password to confirm" type="password" bind:value={password} autocomplete="current-password" />
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={close}>Cancel</Button>
		<Button variant="danger" loading={busy} onclick={remove}>Delete my account</Button>
	{/snippet}
</Modal>
