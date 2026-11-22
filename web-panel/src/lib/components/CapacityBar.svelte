<script lang="ts" module>
	import type { NodeCapacity } from '$lib/api/types';

	/** node.capacity when the hub reports a usable one (max_runs > 0), else null */
	export function capacityOf(node: { capacity?: NodeCapacity | null } | null | undefined): NodeCapacity | null {
		const c = node?.capacity;
		if (!c || typeof c.max_runs !== 'number' || c.max_runs <= 0) return null;
		return {
			max_runs: c.max_runs,
			running: c.running ?? 0,
			queued: c.queued ?? 0,
			max_helpers: c.max_helpers ?? 0,
			helpers_running: c.helpers_running ?? 0
		};
	}
	export function capacityText(c: NodeCapacity): string {
		const parts = [`${c.running}/${c.max_runs} runs`];
		if (c.queued > 0) parts.push(`${c.queued} queued`);
		if (c.helpers_running > 0) parts.push(`${c.helpers_running} helper${c.helpers_running === 1 ? '' : 's'}`);
		return parts.join(' · ');
	}
</script>

<script lang="ts">
	let { capacity, compact = false }: { capacity: NodeCapacity; compact?: boolean } = $props();
	const pct = $derived(Math.min(100, Math.round((capacity.running / capacity.max_runs) * 100)));
	const full = $derived(capacity.running >= capacity.max_runs);
	const text = $derived(capacityText(capacity));
</script>

<span class="inline-flex min-w-0 items-center gap-2" data-testid="capacity">
	<span
		class="relative h-1.5 shrink-0 overflow-hidden rounded-full bg-hover {compact ? 'w-16' : 'w-28'}"
		role="meter"
		aria-label="Runs in use"
		aria-valuemin={0}
		aria-valuemax={capacity.max_runs}
		aria-valuenow={capacity.running}
		aria-valuetext={text}
	>
		<span class="absolute inset-y-0 left-0 rounded-full {full ? 'bg-waiting' : 'bg-running'}" style="width:{pct}%"></span>
	</span>
	<span class="meta truncate tabular-nums" style="letter-spacing:0">{text}</span>
</span>
