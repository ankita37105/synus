<script lang="ts">
	import Modal from './Modal.svelte';
	import Button from './Button.svelte';

	interface Props {
		open: boolean;
		title: string;
		body: string;
		confirmLabel?: string;
		danger?: boolean;
		onconfirm: () => void | Promise<void>;
		onclose: () => void;
	}
	let { open, title, body, confirmLabel = 'Confirm', danger = false, onconfirm, onclose }: Props = $props();
	let busy = $state(false);

	async function go() {
		busy = true;
		try {
			await onconfirm();
		} finally {
			busy = false;
		}
	}
</script>

<Modal {open} {title} width="max-w-md" {onclose}>
	<p class="text-base text-muted">{body}</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant={danger ? 'danger' : 'primary'} loading={busy} onclick={go}>{confirmLabel}</Button>
	{/snippet}
</Modal>
