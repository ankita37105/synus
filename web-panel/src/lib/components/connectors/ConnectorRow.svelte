<script lang="ts">
	// A connected account: status, who it is, how many tools it gives the agent, test and disconnect.
	import { connectorsApi, errMessage, type Connector } from '$lib/api';
	import { toolCount, typeName, unlockLeft } from '$lib/util/connectors';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConnectorIcon from './ConnectorIcon.svelte';

	interface Props {
		connector: Connector;
		iconUrl?: string | undefined;
		ondisconnect: () => void;
		onreconnect?: () => void;
		/** private (zero-knowledge) mode: switch on / unlock / lock / switch off */
		onprivate?: (action: 'enable' | 'unlock' | 'lock' | 'disable') => void;
	}
	let { connector, iconUrl, ondisconnect, onreconnect, onprivate }: Props = $props();
	const left = $derived(unlockLeft(connector.unlocked_until));

	let testing = $state(false);
	let result = $state<{ ok: boolean; text: string } | null>(null);
	const tools = $derived(toolCount(connector));
	const statusText = $derived(
		connector.status === 'connected' ? 'Connected' : connector.status === 'expired' ? 'Needs sign-in' : 'Error'
	);

	async function test() {
		testing = true;
		result = null;
		try {
			const r = await connectorsApi.test(connector.id);
			result = r.ok
				? { ok: true, text: `Works. ${r.tools?.length ?? 0} tools available.` }
				: { ok: false, text: r.error || 'The test failed.' };
		} catch (e) {
			result = { ok: false, text: errMessage(e) };
		} finally {
			testing = false;
		}
	}
</script>

<li class="rounded-lg border border-border bg-surface p-4" data-testid="connector-row" data-label={connector.label}>
	<div class="flex flex-wrap items-center gap-3">
		<ConnectorIcon name={connector.label} {iconUrl} />
		<div class="min-w-0 flex-1">
			<p class="flex flex-wrap items-center gap-2">
				<span class="truncate text-label">{connector.label}</span>
				<Badge tone={connector.status === 'connected' ? 'ok' : connector.status === 'expired' ? 'warn' : 'err'}>{statusText}</Badge>
				{#if connector.private}
					<Badge tone={left ? 'ok' : 'warn'}>{left ? `Private, unlocked ${left}` : 'Private, locked'}</Badge>
				{/if}
			</p>
			<p class="truncate text-sm text-subtle">
				{typeName(connector.type)}{#if connector.account} · {connector.account}{/if}{#if tools !== null} · {tools} {tools === 1 ? 'tool' : 'tools'}{/if}
			</p>
		</div>
		<div class="flex items-center gap-2">
			{#if connector.status !== 'connected' && onreconnect}
				<Button variant="secondary" size="sm" label="Reconnect {connector.label}" onclick={onreconnect}>Reconnect</Button>
			{/if}
			<Button variant="secondary" size="sm" label="Test {connector.label}" loading={testing} onclick={test}>Test</Button>
			{#if onprivate && connector.status === 'connected'}
				{#if !connector.private}
					<Button variant="secondary" size="sm" label="Make {connector.label} private" onclick={() => onprivate('enable')}>Private mode</Button>
				{:else if left}
					<Button variant="secondary" size="sm" label="Lock {connector.label} now" onclick={() => onprivate('lock')}>Lock</Button>
					<Button variant="ghost" size="sm" label="Turn off private mode for {connector.label}" onclick={() => onprivate('disable')}>Turn off private</Button>
				{:else}
					<Button variant="secondary" size="sm" label="Unlock {connector.label}" onclick={() => onprivate('unlock')}>Unlock</Button>
				{/if}
			{/if}
			<Button variant="danger" size="sm" label="Disconnect {connector.label}" onclick={ondisconnect}>Disconnect</Button>
		</div>
	</div>
	{#if result}
		<p class="mt-2 text-sm {result.ok ? 'text-done' : 'text-danger'}" role={result.ok ? 'status' : 'alert'} data-testid="connector-test-result">{result.text}</p>
	{/if}
</li>
