<script lang="ts">
	import type { SubagentRow } from '$lib/state/live.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		sub: SubagentRow;
	}
	let { sub }: Props = $props();
	const running = $derived(sub.state === 'running');
	const dot = $derived(
		sub.state === 'error' || sub.state === 'failed' ? 'error' : running ? 'running' : 'done'
	);
	let open = $state(false);
	const tail = $derived(sub.text.trim());
</script>

<div class="rise rounded-lg border border-border bg-transparent">
	<button
		type="button"
		class="pressable flex w-full items-center gap-3 rounded-lg px-3.5 py-2.5 text-left hover:bg-surface"
		aria-expanded={open}
		onclick={() => (open = !open)}
	>
		<Dot state={dot} />
		<span class="min-w-0 flex-1">
			<span class="eyebrow block">Subagent</span>
			<span class="block truncate text-label font-normal">{sub.goal}</span>
		</span>
		<span class="text-xs text-subtle">{running ? 'Working' : dot === 'error' ? 'Failed' : 'Done'}</span>
	</button>
	{#if tail && (open || running)}
		<pre
			class="max-h-40 overflow-auto whitespace-pre-wrap border-t border-border px-3.5 py-2.5 font-mono text-[12.5px] leading-relaxed text-muted"
			style="letter-spacing:0">{tail}</pre>
	{/if}
</div>
