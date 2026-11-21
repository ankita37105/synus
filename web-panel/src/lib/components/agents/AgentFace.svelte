<script lang="ts">
	// A small round avatar for one agent: its own tint and initials, with the state shown on the
	// face itself (turning arc = working, amber ring = needs you, dashed ring = paused, tiny badge =
	// done or problem). Decorative; the row next to it says the state in words.
	import type { AgentStatus } from '$lib/api/types';
	import { agentHue, monogram } from './meta';

	interface Props {
		id: string;
		name: string;
		status: AgentStatus;
		size?: number;
		/** colour behind the face, used to cut the badge out of it (default: the sidebar) */
		cut?: string;
	}
	let { id, name, status, size = 32, cut = 'var(--sidebar)' }: Props = $props();
	const hue = $derived(agentHue(id));
	const dim = $derived(status === 'stopped' || status === 'queued');
	const badge = $derived(Math.max(10, Math.round(size * 0.4)));
</script>

<span
	class="face-root relative inline-grid shrink-0 place-items-center"
	style="width:{size}px;height:{size}px;--h:{hue};--cut:{cut}"
	aria-hidden="true"
	data-testid="agent-face"
	data-status={status}
>
	<span
		class="face grid h-full w-full place-items-center rounded-full font-semibold leading-none {dim ? 'opacity-50' : ''}"
		style="font-size:{Math.max(8, Math.round(size * 0.4))}px">{monogram(name)}</span
	>
	{#if status === 'running'}
		<span class="face-spin absolute -inset-[2px] rounded-full border-[1.5px] border-transparent"></span>
	{:else if status === 'waiting'}
		<span class="face-wait absolute -inset-[2px] rounded-full border-[1.5px]"></span>
	{:else if status === 'paused'}
		<span class="absolute -inset-[2px] rounded-full border-[1.5px] border-dashed border-[color:var(--subtle)]"></span>
	{/if}
	{#if status === 'done' || status === 'failed'}
		<span
			class="face-badge absolute -bottom-px -right-px grid place-items-center rounded-full text-white {status === 'done' ? 'bg-done' : 'bg-danger'}"
			style="width:{badge}px;height:{badge}px"
		>
			{#if status === 'done'}
				<svg width={Math.round(badge * 0.6)} height={Math.round(badge * 0.6)} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="4" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12l5 5L20 7" /></svg>
			{:else}
				<svg width={Math.round(badge * 0.6)} height={Math.round(badge * 0.6)} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="4" stroke-linecap="round"><path d="M12 6v8M12 18.5v.01" /></svg>
			{/if}
		</span>
	{/if}
</span>

<style>
	/* flat tint, hairline edge: no heavy fills */
	.face {
		background: hsl(var(--h) 70% 58% / 0.2);
		color: hsl(var(--h) 80% 74%);
		box-shadow: inset 0 0 0 1px hsl(var(--h) 70% 62% / 0.3);
		letter-spacing: -0.02em;
	}
	:global([data-theme='light']) .face {
		background: hsl(var(--h) 70% 52% / 0.15);
		color: hsl(var(--h) 70% 30%);
		box-shadow: inset 0 0 0 1px hsl(var(--h) 60% 40% / 0.22);
	}
	.face-badge {
		box-shadow: 0 0 0 2px var(--cut);
	}
	.face-spin {
		border-top-color: hsl(var(--h) 80% 66%);
		border-right-color: hsl(var(--h) 80% 66% / 0.35);
		animation: face-spin 1.1s linear infinite;
	}
	:global([data-theme='light']) .face-spin {
		border-top-color: hsl(var(--h) 70% 42%);
		border-right-color: hsl(var(--h) 70% 42% / 0.3);
	}
	.face-wait {
		border-color: var(--st-waiting);
		animation: pulse-dot 1.4s infinite;
	}
	@keyframes face-spin {
		to {
			transform: rotate(360deg);
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.face-spin,
		.face-wait {
			animation: none;
		}
	}
</style>
