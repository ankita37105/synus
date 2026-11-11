<script lang="ts">
	// One stored secret: shows only label / provider / site, never a value. Lists
	// which servers hold it and offers "Add to this server" where it is missing.
	import type { EnvMeta, ModelMeta, Secret } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import Icon from './Icon.svelte';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		secret: Secret;
		onadd: (nodeId: string) => void;
		onreplace: () => void;
		ondelete: () => void;
	}
	let { secret, onadd, onreplace, ondelete }: Props = $props();

	const sub = $derived(
		secret.kind === 'model'
			? [(secret.meta as ModelMeta).provider, (secret.meta as ModelMeta).default_model]
					.filter(Boolean)
					.join(' · ')
			: ((secret.meta as EnvMeta).site_url ?? '')
	);
	const missing = $derived(
		app.sealableNodes.filter((n) => !secret.nodes.includes(n.id))
	);
	const holders = $derived(
		secret.nodes.map((id) => ({
			id,
			name: app.nodes.find((n) => n.id === id)?.name ?? 'Removed server',
			ack: live.acks[secret.id]?.[id]
		}))
	);
</script>

<li class="rise py-4">
	<div class="flex items-center gap-3.5">
		<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-border text-muted">
			<Icon name={secret.kind === 'model' ? 'key' : 'globe'} size={16} />
		</span>
		<div class="min-w-0 flex-1">
			<p class="truncate text-label">{secret.label}</p>
			<p class="truncate text-sm text-subtle">{sub}</p>
		</div>
		<Button variant="ghost" size="sm" onclick={onreplace}>Replace</Button>
		<Button variant="ghost" size="sm" icon label="Delete {secret.label}" onclick={ondelete}><Icon name="trash" size={15} /></Button>
	</div>
	<div class="ml-[50px] mt-2 flex flex-wrap items-center gap-x-4 gap-y-1.5">
		{#each holders as h (h.id)}
			<span class="inline-flex items-center gap-1.5 text-xs text-muted" title={h.ack?.ok === false ? (h.ack.error ?? 'The server could not store this') : 'Locked to this server'}>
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
</li>
