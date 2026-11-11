<script lang="ts">
	import { onMount } from 'svelte';
	import { api, type Rule, type RuleMode } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Select from '$lib/components/Select.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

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

<svelte:head><title>Permissions · Synus</title></svelte:head>

<section>
	<h2 class="text-label">Rules</h2>
	<p class="mb-6 mt-1 max-w-xl text-sm text-muted">
		Describe an action in plain language and choose how your agent handles it. Anything not covered is decided by the agent’s judgement, and risky commands still ask you first.
	</p>

	{#if loading}
		<div class="flex justify-center py-12 text-subtle"><Spinner size={18} /></div>
	{:else}
		<ul class="space-y-3">
			{#each rules as r, i (r.id)}
				<li class="rise flex flex-col gap-2 sm:flex-row sm:items-center">
					<input
						class="pressable h-10 min-w-0 flex-1 rounded-md border border-border bg-transparent px-3 text-base placeholder:text-subtle hover:border-border-strong focus:border-accent focus:outline-none"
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
				<li class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No rules yet.</li>
			{/each}
		</ul>
		<div class="mt-5 flex items-center gap-3">
			<Button variant="secondary" size="sm" onclick={add}><Icon name="plus" size={14} /> Add rule</Button>
			<span class="flex-1"></span>
			<Button variant="primary" disabled={!dirty} loading={busy} onclick={save}>Save changes</Button>
		</div>
	{/if}
</section>
