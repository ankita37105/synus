<script lang="ts">
	// One key + model inside the group editor. Weight shows for "Spread by weight", the order buttons for
	// "Try in order"; the on/off switch is always there.
	import { modelsForKey, providerLabel, type MemberDraft, type PoolStrategy } from '$lib/api/pools';
	import type { HubModel, ModelMeta, Secret } from '$lib/api/types';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';
	import Input from '../Input.svelte';
	import Select from '../Select.svelte';
	import Switch from '$lib/components/Switch.svelte';

	interface Props {
		member: MemberDraft;
		strategy: PoolStrategy;
		keys: Secret[];
		models: HubModel[];
		index: number;
		count: number;
		error?: string | undefined;
		onremove: () => void;
		onmove: (dir: -1 | 1) => void;
	}
	let { member = $bindable(), strategy, keys, models, index, count, error, onremove, onmove }: Props = $props();

	const keyOptions = $derived(
		keys.map((k) => {
			const m = k.meta as ModelMeta;
			return { value: k.id, label: `${k.label} · ${providerLabel(m.provider)}${m.storage === 'hub' ? '' : ' (my server)'}` };
		})
	);
	const key = $derived(keys.find((k) => k.id === member.secret_id));
	const modelOptions = $derived.by(() => {
		const list = key ? modelsForKey(key, models) : [];
		if (member.model && !list.includes(member.model)) list.unshift(member.model);
		return list.map((m) => ({ value: m, label: m }));
	});

	function pickKey(id: string) {
		member.secret_id = id;
		const k = keys.find((x) => x.id === id);
		member.model = k ? (modelsForKey(k, models)[0] ?? '') : '';
	}
</script>

<div class="rounded-lg border border-border p-3" data-testid="member-row">
	<div class="grid gap-3 sm:grid-cols-2">
		<Select label="Key" value={member.secret_id} options={keyOptions.length ? keyOptions : [{ value: '', label: 'No keys yet' }]} onchange={pickKey} />
		<Select label="Model" bind:value={member.model} options={modelOptions.length ? modelOptions : [{ value: '', label: 'Pick a key first' }]} />
	</div>
	<div class="mt-3 flex flex-wrap items-end justify-between gap-3">
		<div class="flex flex-wrap items-end gap-4">
			{#if strategy === 'weighted'}
				<Input class="w-28" label="Weight" bind:value={member.weight} placeholder="1" mono hint="1 to 1000" />
			{/if}
			<div class="flex items-center gap-2 pb-2">
				<Switch checked={member.enabled} label="Use {key?.label ?? 'this key'} in the group" onchange={(v) => (member.enabled = v)} />
				<span class="text-sm text-muted">{member.enabled ? 'On' : 'Off'}</span>
			</div>
		</div>
		<div class="flex items-center gap-0.5 pb-1">
			{#if strategy === 'priority'}
				<Button variant="ghost" size="sm" icon label="Move up" disabled={index === 0} onclick={() => onmove(-1)}><Icon name="arrow-up" size={15} /></Button>
				<Button variant="ghost" size="sm" icon label="Move down" disabled={index === count - 1} onclick={() => onmove(1)}><span class="inline-block rotate-180"><Icon name="arrow-up" size={15} /></span></Button>
			{/if}
			<Button variant="ghost" size="sm" icon label="Remove from group" onclick={onremove}><Icon name="trash" size={15} /></Button>
		</div>
	</div>
	{#if strategy === 'priority'}
		<p class="mt-1 text-xs text-subtle">{index === 0 ? 'Tried first.' : `Tried number ${index + 1}, when the ones above fail.`}</p>
	{/if}
	{#if error}<p class="mt-2 text-sm text-danger" role="alert">{error}</p>{/if}
</div>
