<script lang="ts">
	import Icon from './Icon.svelte';
	import Button from './Button.svelte';
	import { app } from '$lib/state/app.svelte';
	interface Props {
		/** show the "Connect a server" button (hidden when already on that page) */
		action?: boolean;
	}
	let { action = true }: Props = $props();
	const mismatch = $derived(app.mismatchedNodes.length > 0);
	const needsVerify = $derived(app.unverifiedNodes.length > 0);
</script>

<div class="flex items-start gap-3.5 rounded-lg border border-border bg-surface p-4">
	<span class="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="lock" size={16} /></span>
	<div class="min-w-0 flex-1">
		{#if needsVerify}
			<p class="text-label">Verify your server first</p>
			<p class="mt-0.5 text-sm text-muted">
				Keys are only locked to a server whose key you’ve confirmed. Check its fingerprint on the Servers page.
			</p>
		{:else if mismatch}
			<p class="text-label text-danger">A server’s key changed</p>
			<p class="mt-0.5 text-sm text-muted">
				Synus won’t send anything to a server whose key no longer matches the one you verified. See the Servers page.
			</p>
		{:else}
			<p class="text-label">Connect a server first</p>
			<p class="mt-0.5 text-sm text-muted">
				Keys are locked to your server, so Synus can’t read them. We need your server’s public key
				before anything can be encrypted.
			</p>
		{/if}
		{#if action}
			<Button href="/servers" variant="secondary" size="sm" class="mt-3">Go to Servers</Button>
		{/if}
	</div>
</div>
