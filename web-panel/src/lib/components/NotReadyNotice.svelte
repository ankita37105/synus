<script lang="ts">
	// Shown inline when the hub answers 409 no_server_ready on send: the chosen server cannot take the
	// message right now. Never falls back silently: the user picks "Run in Synus cloud this time" or "Wait".
	import { notices } from '$lib/state/notices.svelte';
	import { NOT_READY_REASON } from '$lib/state/runtarget';
	import Icon from './Icon.svelte';
	import Button from './Button.svelte';

	interface Props {
		/** the cloud run was accepted: the composer clears its draft */
		oncloud?: () => void;
	}
	let { oncloud }: Props = $props();
	let busy = $state(false);
	const n = $derived(notices.notReady);

	async function cloud() {
		if (!n || busy) return;
		busy = true;
		try {
			if (await n.runInCloud()) oncloud?.();
		} finally {
			busy = false;
		}
	}
</script>

{#if n}
	<div class="mb-3 flex items-start gap-3.5 rounded-lg border border-border bg-surface p-4" role="status" data-testid="not-ready-notice" data-reason={n.reason}>
		<span class="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="server" size={16} /></span>
		<div class="min-w-0 flex-1">
			<p class="text-label" data-testid="not-ready-title">Your server {n.node_name ?? ''} is {NOT_READY_REASON[n.reason] ?? 'not ready'}</p>
			<p class="mt-0.5 text-sm text-muted">
				{#if n.cloud_available}
					Synus did not send your message anywhere else. You can run it in Synus cloud just this once, or wait for the server. Your text is still in the box.
				{:else}
					Synus cloud can’t take it either, because no model key is stored on Synus. Wait for the server, or add a model key. Your text is still in the box.
				{/if}
			</p>
			<div class="mt-3 flex flex-wrap gap-2">
				{#if n.cloud_available}
					<Button variant="primary" size="sm" loading={busy} onclick={cloud}>Run in Synus cloud this time</Button>
				{:else}
					<Button href="/settings/models" variant="secondary" size="sm">Add a model key</Button>
				{/if}
				<Button variant="ghost" size="sm" onclick={() => (notices.notReady = null)}>Wait</Button>
			</div>
		</div>
	</div>
{/if}
