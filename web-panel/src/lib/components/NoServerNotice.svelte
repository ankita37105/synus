<script lang="ts">
	// Shown inline when the hub answers 409 no_server_available on send.
	import { notices } from '$lib/state/notices.svelte';
	import Icon from './Icon.svelte';
	import Button from './Button.svelte';
</script>

{#if notices.noServer}
	<div class="mb-3 flex items-start gap-3.5 rounded-lg border border-border bg-surface p-4" role="status" data-testid="no-server-notice">
		<span class="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="server" size={16} /></span>
		<div class="min-w-0 flex-1">
			<p class="text-label">Nothing is set up to run this yet</p>
			<p class="mt-0.5 text-sm text-muted">
				Add a model key and Synus runs your chats for you, no server needed. Or connect a server that’s online and has a model key. Then send your message again. Your text is still in the box.
			</p>
			<div class="mt-3 flex flex-wrap gap-2">
				<Button href="/settings/models" variant="primary" size="sm">Add a model key</Button>
				<Button href="/settings/servers" variant="secondary" size="sm">Connect a server</Button>
				<Button variant="ghost" size="sm" onclick={() => (notices.noServer = false)}>Dismiss</Button>
			</div>
		</div>
	</div>
{/if}
