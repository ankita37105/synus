<script lang="ts">
	// One model key under its provider: label, where it is stored, default model, test, warnings.
	// Never shows a key value.
	import type { ModelMeta, Secret } from '$lib/api/types';
	import { storageLabel } from '$lib/api/pools';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import Icon from '../Icon.svelte';
	import Button from '../Button.svelte';
	import Dot from '../Dot.svelte';
	import Badge from '../Badge.svelte';

	interface Props {
		secret: Secret;
		/** aliases of the groups this key is in */
		pools?: string[];
		/** the hub got a 401/403 from this key */
		authFailed?: boolean;
		onadd: (nodeId: string) => void;
		onreplace: () => void;
		ondelete: () => void;
		ontest?: () => void;
		testing?: boolean;
	}
	let { secret, pools = [], authFailed = false, onadd, onreplace, ondelete, ontest, testing = false }: Props = $props();

	const meta = $derived(secret.meta as ModelMeta);
	const onHub = $derived(meta.storage === 'hub');
	const sub = $derived([meta.provider, meta.default_model].filter(Boolean).join(' · '));
	const missing = $derived(onHub ? [] : app.sealableNodes.filter((n) => !secret.nodes.includes(n.id)));
	const holders = $derived(
		secret.nodes.map((id) => ({
			id,
			name: app.nodes.find((n) => n.id === id)?.name ?? 'Removed server',
			ack: live.acks[secret.id]?.[id]
		}))
	);
</script>

<li class="rise py-4" data-testid="provider-key">
	<div class="flex items-center gap-3.5">
		<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-border text-muted">
			<Icon name="key" size={16} />
		</span>
		<div class="min-w-0 flex-1">
			<p class="flex flex-wrap items-center gap-x-2 gap-y-1 text-label">
				<span class="truncate">{secret.label}</span>
				<span data-testid="storage-badge" title={onHub ? 'Stored encrypted on Synus. Works without a server.' : 'Locked to your server. Only it can unlock this key.'}>
					<Badge tone={onHub ? 'accent' : 'neutral'}>{onHub ? 'Synus' : 'Server'}</Badge>
				</span>
			</p>
			<p class="truncate text-sm text-subtle">{sub}</p>
		</div>
		<div class="flex shrink-0 items-center gap-0.5">
			{#if onHub && ontest}<Button variant="ghost" size="sm" loading={testing} onclick={ontest}>Test</Button>{/if}
			<Button variant="ghost" size="sm" onclick={onreplace}>Replace</Button>
			<Button variant="ghost" size="sm" icon label="Delete {secret.label}" onclick={ondelete}><Icon name="trash" size={15} /></Button>
		</div>
	</div>
	<div class="ml-[50px] mt-2 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs text-muted">
		<span data-testid="storage-where">{storageLabel(secret)}</span>
		{#if pools.length}<span data-testid="key-pools">In group{pools.length > 1 ? 's' : ''}: {pools.join(', ')}</span>{/if}
		{#each holders as h (h.id)}
			<span class="inline-flex items-center gap-1.5" title={h.ack?.ok === false ? (h.ack.error ?? 'The server could not store this') : 'Locked to this server'}>
				<Dot state={h.ack?.ok === false ? 'error' : 'done'} size={6} />
				{h.name}{h.ack?.ok === false ? ' (failed)' : ''}
			</span>
		{/each}
		{#each missing as n (n.id)}
			<button type="button" class="pressable inline-flex items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted hover:border-border-strong hover:text-fg" onclick={() => onadd(n.id)}>
				<Icon name="plus" size={12} /> Add to {n.name}
			</button>
		{/each}
	</div>
	{#if authFailed}
		<p class="ml-[50px] mt-2 flex items-start gap-1.5 text-sm text-danger" role="alert" data-testid="key-auth-failed">
			<Icon name="alert" size={14} class="mt-[3px] shrink-0" />
			<span>The provider rejected this key, so groups skip it for now. Use Replace to paste a working key, then Test.</span>
		</p>
	{/if}
</li>
