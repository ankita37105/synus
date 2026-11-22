<script lang="ts">
	// One tile in the "Add a connector" gallery (built-ins and catalog entries share it).
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Dot from '../Dot.svelte';
	import ConnectorIcon from './ConnectorIcon.svelte';

	interface Props {
		name: string;
		description: string;
		/** "Sign in" / "API key" / "Runs on your server" */
		badge: string;
		iconUrl?: string | undefined;
		connected?: boolean;
		busy?: boolean;
		/** when set the action is disabled and this explains why */
		unavailable?: string;
		actionLabel?: string;
		onaction: () => void;
		testid?: string;
	}
	let {
		name,
		description,
		badge,
		iconUrl,
		connected = false,
		busy = false,
		unavailable = '',
		actionLabel = 'Connect',
		onaction,
		testid = 'connector-card'
	}: Props = $props();
	const uid = `cc${Math.random().toString(36).slice(2, 9)}`;
</script>

<li
	class="flex flex-col gap-3 rounded-card border border-border bg-surface p-4 transition-colors duration-fast ease-out hover:border-border-strong"
	data-testid={testid}
	data-name={name}
>
	<div class="flex items-start gap-3">
		<ConnectorIcon {name} {iconUrl} />
		<div class="min-w-0 flex-1">
			<h3 class="truncate text-label" id="{uid}-n">{name}</h3>
			<div class="mt-1"><Badge tone={connected ? 'ok' : 'neutral'}>{connected ? 'Connected' : badge}</Badge></div>
		</div>
	</div>
	<p class="line-clamp-2 flex-1 text-sm text-muted" id="{uid}-d">{description}</p>
	{#if unavailable}
		<p class="text-sm text-subtle" id="{uid}-u">{unavailable}</p>
	{/if}
	{#if connected}
		<p class="flex items-center gap-2 text-sm text-done"><Dot state="done" size={6} /> Ready to use</p>
	{:else}
		<Button
			variant="secondary"
			size="sm"
			class="self-start"
			label="{actionLabel} {name}"
			loading={busy}
			disabled={!!unavailable}
			onclick={onaction}>{actionLabel}</Button
		>
	{/if}
</li>
