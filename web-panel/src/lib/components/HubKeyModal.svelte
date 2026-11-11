<script lang="ts">
	// Replace the value of a key stored on Synus. The new value is sent once over HTTPS and the
	// field is cleared right after.
	import { api, errMessage, type Secret } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from './Modal.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';

	interface Props {
		secret: Secret | null;
		onclose: () => void;
	}
	let { secret, onclose }: Props = $props();

	let value = $state('');
	let busy = $state(false);
	let error = $state('');

	function close() {
		value = '';
		error = '';
		onclose();
	}
	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!secret) return;
		if (!value.trim()) return void (error = 'Paste your API key.');
		busy = true;
		error = '';
		try {
			const sent = value.trim();
			value = '';
			await api.updateSecret(secret.id, { value: sent });
			await app.refreshAfterChange();
			toast.ok(`${secret.label} updated.`);
			onclose();
		} catch (err) {
			error = errMessage(err);
		} finally {
			value = '';
			busy = false;
		}
	}
</script>

<Modal
	open={!!secret}
	title="Replace “{secret?.label ?? ''}”"
	description="Stored encrypted on Synus so it can run your requests."
	onclose={close}
	width="max-w-md"
>
	{#if secret}
		<form id="hub-key-form" class="space-y-4 pb-2" onsubmit={submit} autocomplete="off">
			<Input label="API key" type="password" bind:value autocomplete="off" mono placeholder="Paste the new key" />
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		</form>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={close}>Cancel</Button>
		<Button type="submit" variant="primary" loading={busy} onclick={() => (document.getElementById('hub-key-form') as HTMLFormElement | null)?.requestSubmit()}>Save key</Button>
	{/snippet}
</Modal>
