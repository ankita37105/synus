<script lang="ts">
	// Live state of one pool member: a dot, plain words, how long a cooling member rests,
	// and the latency (from the last Test, else from real traffic).
	import { cooldownLeft, formatLatency, memberState, type MemberHealth, type PoolTestResult } from '$lib/api/pools';
	import Dot from '../Dot.svelte';

	interface Props {
		health?: MemberHealth | undefined;
		result?: PoolTestResult | undefined;
		/** a key that is no longer in the user's list */
		missing?: boolean;
	}
	let { health, result, missing = false }: Props = $props();

	const st = $derived(missing ? { label: 'Key removed', tone: 'error' as const } : memberState(health));
	const left = $derived(health?.state === 'cooldown' ? cooldownLeft(health.cooldown_until) : null);
	const latency = $derived(result?.ok ? formatLatency(result.latency_ms) : result ? '' : formatLatency(health?.latency_ms));
</script>

<span class="inline-flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted" data-testid="member-health" data-state={missing ? 'missing' : (health?.state ?? 'unknown')}>
	<span class="inline-flex items-center gap-1.5">
		<Dot state={st.tone} size={7} />
		<span data-testid="member-state">{st.label}{left ? ` · back in ${left}` : ''}</span>
	</span>
	{#if result && !result.ok}
		<span class="text-danger" data-testid="member-error">{result.error || 'Failed'}</span>
	{:else if latency}
		<span class="font-mono" data-testid="member-latency">{latency}</span>
	{/if}
	{#if health?.last_error && !result && health.state !== 'ok'}
		<span class="truncate text-subtle" title={health.last_error}>{health.last_error}</span>
	{/if}
</span>
