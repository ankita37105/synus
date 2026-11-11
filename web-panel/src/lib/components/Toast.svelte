<script lang="ts">
	// Toast stack. Renders the global `toast` state; errors show the hub's real message.
	import { fly } from 'svelte/transition';
	import { toast } from '$lib/state/toast.svelte';
	import Icon from './Icon.svelte';

	const dot = {
		info: 'var(--accent)',
		ok: 'var(--st-done)',
		warn: 'var(--st-waiting)',
		err: 'var(--st-error)'
	};
</script>

<div
	class="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4"
	aria-live="polite"
>
	{#each toast.items as t (t.id)}
		<div
			role={t.variant === 'err' ? 'alert' : 'status'}
			class="pointer-events-auto flex max-w-md items-start gap-3 rounded-lg border border-border-strong bg-raised py-2.5 pl-3.5 pr-2 text-sm shadow-pop"
			in:fly={{ y: 12, duration: 180 }}
			out:fly={{ y: 8, duration: 140 }}
		>
			<span class="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full" style="background:{dot[t.variant]}"></span>
			<span class="min-w-0 flex-1 break-words leading-snug">{t.text}</span>
			<button
				type="button"
				aria-label="Dismiss"
				class="pressable flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg"
				onclick={() => toast.dismiss(t.id)}><Icon name="x" size={14} /></button
			>
		</div>
	{/each}
</div>
