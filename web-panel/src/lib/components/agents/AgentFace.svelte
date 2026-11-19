<script lang="ts">
	// A friendly round avatar for one agent: its own colour and number/initials, with the state
	// shown on the face itself (spinning ring = working, amber ring = needs you, small badge = done
	// or problem). Decorative; the row next to it says the state in words.
	import type { AgentStatus } from '$lib/api/types';
	import { agentHue, monogram } from './meta';

	interface Props {
		id: string;
		name: string;
		status: AgentStatus;
		size?: number;
	}
	let { id, name, status, size = 32 }: Props = $props();
	const hue = $derived(agentHue(id));
	const dim = $derived(status === 'stopped' || status === 'queued');
</script>

<span class="relative inline-grid shrink-0 place-items-center" style="width:{size}px;height:{size}px" aria-hidden="true" data-testid="agent-face" data-status={status}>
	<span
		class="grid h-full w-full place-items-center rounded-full font-semibold {dim ? 'opacity-50' : ''}"
		style="background: radial-gradient(circle at 32% 28%, hsl({hue} 80% 72%), hsl({hue} 65% 48%)); color: hsl({hue} 90% 12%); font-size:{Math.round(size * 0.38)}px"
		>{monogram(name)}</span
	>
	{#if status === 'running'}
		<span class="face-spin absolute -inset-[3px] rounded-full border-2 border-transparent" style="border-top-color: hsl({hue} 80% 65%); border-right-color: hsl({hue} 80% 65%)"></span>
	{:else if status === 'waiting'}
		<span class="absolute -inset-[3px] rounded-full border-2 border-[color:var(--st-waiting)]" style="animation: pulse-dot 1.4s infinite"></span>
	{/if}
	{#if status === 'done' || status === 'failed' || status === 'waiting'}
		<span
			class="absolute -bottom-0.5 -right-0.5 grid place-items-center rounded-full border-2 border-sidebar text-[9px] font-bold leading-none text-white {status === 'done' ? 'bg-done' : status === 'failed' ? 'bg-danger' : 'bg-waiting'}"
			style="width:{Math.max(14, size * 0.42)}px;height:{Math.max(14, size * 0.42)}px"
		>
			{#if status === 'done'}<svg width="8" height="8" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="4" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12l5 5L20 7" /></svg>{:else}!{/if}
		</span>
	{/if}
</span>

<style>
	.face-spin {
		animation: face-spin 1.1s linear infinite;
	}
	@keyframes face-spin {
		to {
			transform: rotate(360deg);
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.face-spin {
			animation: none;
		}
	}
</style>
