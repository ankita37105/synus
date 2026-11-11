<script lang="ts">
	// Google is one sign-in where the user picks what the agent may do.
	import { scopeLabel } from '$lib/util/connectors';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';

	interface Props {
		open: boolean;
		scopes: string[];
		busy?: boolean;
		onclose: () => void;
		onstart: (scopes: string[]) => void;
	}
	let { open, scopes, busy = false, onclose, onstart }: Props = $props();

	// read-only access is on by default; sending and uploading is opt-in
	let picked = $state<string[]>([]);
	$effect(() => {
		if (open) picked = scopes.filter((s) => !/send|upload|write|events/i.test(s));
	});
	const toggle = (s: string) => (picked = picked.includes(s) ? picked.filter((x) => x !== s) : [...picked, s]);
</script>

<Modal
	{open}
	title="Connect Google"
	description="Choose what your agent can use. You can disconnect any time."
	width="max-w-md"
	{onclose}
>
	<fieldset class="space-y-1.5">
		<legend class="sr-only">Google permissions</legend>
		{#each scopes as s (s)}
			<label class="pressable flex cursor-pointer items-center gap-3 rounded-md border border-border px-3 py-2 hover:border-border-strong">
				<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={picked.includes(s)} onchange={() => toggle(s)} />
				<span class="flex-1 text-label font-normal capitalize">{scopeLabel(s)}</span>
			</label>
		{/each}
	</fieldset>
	<p class="mt-3 text-sm text-subtle">Sending email, creating events and uploading files ask for your approval first unless your rules say otherwise.</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} disabled={picked.length === 0} onclick={() => onstart(picked)}>Continue to Google</Button>
	{/snippet}
</Modal>
