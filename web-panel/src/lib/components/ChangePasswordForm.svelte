<script lang="ts">
	// Change password. Other sessions are signed out by the hub; this one stays.
	import { api, errMessage } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';

	let current = $state('');
	let next = $state('');
	let confirm = $state('');
	let busy = $state(false);
	let error = $state('');

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!current) return void (error = 'Enter your current password.');
		if (next.length < 8) return void (error = 'The new password must be at least 8 characters.');
		if (new TextEncoder().encode(next).length > 72) return void (error = 'The new password is too long (72 bytes at most).');
		if (next !== confirm) return void (error = 'The new passwords don’t match.');
		busy = true;
		try {
			const r = await api.changePassword({ current_password: current, new_password: next });
			const n = r?.revoked_sessions ?? 0;
			toast.ok(n > 0 ? `Password changed. ${n} other ${n === 1 ? 'session was' : 'sessions were'} signed out.` : 'Password changed.');
			window.dispatchEvent(new CustomEvent('synus:sessions-changed'));
		} catch (err) {
			error = errMessage(err);
		} finally {
			current = '';
			next = '';
			confirm = '';
			busy = false;
		}
	}
</script>

<form class="max-w-sm space-y-4" onsubmit={submit} autocomplete="off" aria-label="Change password">
	<Input label="Current password" type="password" bind:value={current} autocomplete="current-password" />
	<Input label="New password" type="password" bind:value={next} autocomplete="new-password" hint="At least 8 characters." />
	<Input label="Confirm new password" type="password" bind:value={confirm} autocomplete="new-password" />
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="secondary" loading={busy}>Change password</Button>
</form>
