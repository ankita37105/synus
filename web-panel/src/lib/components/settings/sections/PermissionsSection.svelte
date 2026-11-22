<script lang="ts">
	import { onMount } from 'svelte';
	import { api, type Rule, type RuleMode } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '../../Button.svelte';
	import Icon from '../../Icon.svelte';
	import Select from '../../Select.svelte';
	import Spinner from '../../Spinner.svelte';
	import SettingsSection from '../SettingsSection.svelte';

	let rules = $state<Rule[]>([]);
	let saved = $state('[]');
	let loading = $state(true);
	let busy = $state(false);

	const dirty = $derived(JSON.stringify(rules) !== saved);
	const modes: { value: RuleMode; label: string }[] = [
		{ value: 'auto', label: 'Do it automatically' },
		{ value: 'when_told', label: 'Only when I ask' },
		{ value: 'ask', label: 'Ask me first' },
		{ value: 'hand_off', label: 'Hand it to me' }
	];

	onMount(async () => {
		try {
			rules = await api.rules();
			saved = JSON.stringify(rules);
		} catch (e) {
			toast.err(e);
		} finally {
			loading = false;
		}
	});

	function add() {
		rules = [...rules, { id: crypto.randomUUID(), action: '', mode: 'ask' }];
	}
	async function save() {
		const clean = rules.filter((r) => r.action.trim()).map((r) => ({ ...r, action: r.action.trim() }));
		busy = true;
		try {
			rules = await api.putRules(clean);
			saved = JSON.stringify(rules);
			toast.ok('Permissions saved.');
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
</script>

<SettingsSection
	id="perm-rules"
	title="Rules"
	description="Describe an action in plain words and choose how your agent handles it. Anything else is left to its judgement; risky commands still ask you."
>
	{#snippet actions()}
		{#if !loading}<Button variant="secondary" size="sm" onclick={add}><Icon name="plus" size={14} /> Add rule</Button>{/if}
	{/snippet}

	{#if loading}
		<div class="flex justify-center py-12 text-subtle"><Spinner size={18} /></div>
	{:else}
		<ul class="divide-y divide-border border-y border-border">
			{#each rules as r, i (r.id)}
				<li class="rise flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:gap-3">
					<input
						class="pressable h-10 min-w-0 flex-1 rounded-ctl border border-[var(--input-border)] bg-transparent px-3 text-[16px] md:text-base placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus:ring-2 focus:ring-[var(--accent-soft)]"
						placeholder="e.g. Delete files outside my projects folder"
						aria-label="Action"
						bind:value={rules[i]!.action}
					/>
					<div class="flex items-center gap-2">
						<Select class="w-48" bind:value={rules[i]!.mode} options={modes} />
						<Button variant="ghost" size="md" icon label="Remove rule" onclick={() => (rules = rules.filter((x) => x.id !== r.id))}><Icon name="trash" size={15} /></Button>
					</div>
				</li>
			{:else}
				<li class="py-4 text-sm text-muted">No rules yet. Your agent uses its own judgement.</li>
			{/each}
		</ul>
		<div class="mt-4 flex justify-end">
			<Button variant="primary" disabled={!dirty} loading={busy} onclick={save}>Save changes</Button>
		</div>
	{/if}
</SettingsSection>
