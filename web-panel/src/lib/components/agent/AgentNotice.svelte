<script lang="ts">
	// Shown in place of a tab's content when the agent cannot be reached or does not support a call.
	import { errMessage } from '$lib/api/client';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { noticeKind } from './load.svelte';

	interface Props {
		error: unknown;
		onretry?: () => void;
	}
	let { error, onretry }: Props = $props();
	const kind = $derived(noticeKind(error));
	const title = $derived(
		kind === 'offline'
			? 'Your server is offline'
			: kind === 'unsupported'
				? 'Not available on this server yet'
				: 'Could not reach the agent'
	);
	const body = $derived(
		kind === 'offline'
			? 'Synus can only change the agent while the server is online. Check that it is running, then try again.'
			: kind === 'unsupported'
				? 'Update the server to the latest version to use this.'
				: errMessage(error)
	);
</script>

<div class="rise flex items-start gap-3 rounded-lg border border-border px-4 py-4" role="status" data-testid="agent-notice" data-kind={kind}>
	<Icon name="alert" class="mt-0.5 text-waiting" />
	<div class="min-w-0 flex-1">
		<p class="text-base">{title}</p>
		<p class="mt-0.5 text-sm text-muted">{body}</p>
	</div>
	{#if onretry}<Button size="sm" variant="secondary" onclick={onretry}>Try again</Button>{/if}
</div>
