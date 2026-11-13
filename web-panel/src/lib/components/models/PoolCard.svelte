<script lang="ts">
	// One load-balancing group: alias, strategy in plain words, members with live health, Test.
	import { byPriority, formatLatency, poolsApi, strategyLabel, type Pool, type PoolTestResult } from '$lib/api/pools';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '../Button.svelte';
	import Badge from '../Badge.svelte';
	import Icon from '../Icon.svelte';
	import PoolHealth from './PoolHealth.svelte';
	import { poolsState } from './poolsState.svelte';

	interface Props {
		pool: Pool;
		onedit: () => void;
		ondelete: () => void;
	}
	let { pool, onedit, ondelete }: Props = $props();

	let testing = $state(false);
	let results = $state<PoolTestResult[] | null>(null);

	const members = $derived(pool.strategy === 'priority' ? byPriority(pool.members) : pool.members);
	const label = (secretId: string, fallback?: string) => app.secrets.find((s) => s.id === secretId)?.label ?? fallback ?? 'Removed key';
	const resultOf = (secretId: string, model: string) => results?.find((r) => r.secret_id === secretId && r.model === model);
	const passed = $derived(results ? results.filter((r) => r.ok).length : 0);

	async function test() {
		testing = true;
		try {
			results = await poolsApi.test(pool.id);
			await poolsState.refreshHealth([pool.id]);
			const bad = results.length - results.filter((r) => r.ok).length;
			if (bad === 0) toast.ok(`All ${results.length} keys in ${pool.alias} answered.`);
			else toast.warn(`${bad} of ${results.length} keys in ${pool.alias} did not answer.`);
		} catch (e) {
			toast.err(e);
		} finally {
			testing = false;
		}
	}
</script>

<article class="rise rounded-lg border border-border p-4" data-testid="pool-card" data-alias={pool.alias}>
	<div class="flex items-start gap-3">
		<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="layers" size={16} /></span>
		<div class="min-w-0 flex-1">
			<p class="flex flex-wrap items-center gap-x-2 gap-y-1 text-label">
				<span class="truncate font-mono text-sm" data-testid="pool-alias">{pool.alias}</span>
				<Badge>{strategyLabel(pool.strategy)}</Badge>
			</p>
			<p class="text-sm text-subtle">Pick “{pool.alias}” as the model in a chat to use this group.</p>
		</div>
		<div class="flex shrink-0 items-center gap-0.5">
			<Button variant="ghost" size="sm" loading={testing} onclick={test}><span data-testid="pool-test">Test</span></Button>
			<Button variant="ghost" size="sm" onclick={onedit}>Edit</Button>
			<Button variant="ghost" size="sm" icon label="Delete group {pool.alias}" onclick={ondelete}><Icon name="trash" size={15} /></Button>
		</div>
	</div>

	<div class="ml-0 mt-3 divide-y divide-border sm:ml-[50px]" role="group" aria-label="Keys in {pool.alias}">
		{#each members as m, i (m.secret_id + '|' + m.model)}
			{@const gone = !app.secrets.some((s) => s.id === m.secret_id)}
			<div class="flex flex-col gap-1 py-2 sm:flex-row sm:items-center sm:gap-3" data-testid="pool-member" class:opacity-60={!m.enabled}>
				<p class="min-w-0 flex-1 truncate text-sm">
					{#if pool.strategy === 'priority'}<span class="mr-1.5 text-subtle">{i + 1}.</span>{/if}
					<span>{label(m.secret_id, m.label)}</span>
					<span class="font-mono text-xs text-subtle"> · {m.model}</span>
					{#if pool.strategy === 'weighted' && m.weight !== 1}<span class="text-xs text-subtle"> · weight {m.weight}</span>{/if}
				</p>
				<PoolHealth health={poolsState.healthOf(pool.id, m.secret_id, m.model)} result={resultOf(m.secret_id, m.model)} missing={gone} />
			</div>
		{/each}
	</div>
	{#if results}
		<p class="mt-2 text-xs text-muted sm:ml-[50px]" data-testid="pool-test-summary" role="status">
			{passed} of {results.length} answered{results.some((r) => r.ok) ? `, fastest ${formatLatency(Math.min(...results.filter((r) => r.ok).map((r) => r.latency_ms ?? 0)))}` : ''}.
		</p>
	{/if}
</article>
