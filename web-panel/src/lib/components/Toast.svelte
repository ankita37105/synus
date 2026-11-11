<script lang="ts">
	// Toast stack. Renders the global `toast` state; errors show the hub's real message.
	// One persistent polite live region carries info/success/warning toasts; error toasts are
	// role="alert" on their own. A toast stops counting down while it is hovered or focused.
	import { fly } from 'svelte/transition';
	import { toast, type ToastItem } from '$lib/state/toast.svelte';
	import { dur, portal } from '$lib/util/a11y';
	import Icon from './Icon.svelte';

	const dot = {
		info: 'var(--accent)',
		ok: 'var(--st-done)',
		warn: 'var(--st-waiting)',
		err: 'var(--st-error)'
	};
	const calm = $derived(toast.items.filter((t) => t.variant !== 'err'));
	const errors = $derived(toast.items.filter((t) => t.variant === 'err'));
</script>

{#snippet card(t: ToastItem, role: 'alert' | undefined)}
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div
		{role}
		class="pointer-events-auto flex max-w-md items-start gap-3 rounded-lg border border-border-strong bg-raised py-2.5 pl-3.5 pr-2 text-sm shadow-pop"
		in:fly={{ y: 12, duration: dur(180) }}
		out:fly={{ y: 8, duration: dur(140) }}
		onmouseenter={() => toast.pause(t.id)}
		onmouseleave={() => toast.resume(t.id)}
		onfocusin={() => toast.pause(t.id)}
		onfocusout={() => toast.resume(t.id)}
	>
		<span class="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full" style="background:{dot[t.variant]}" aria-hidden="true"></span>
		<span class="min-w-0 flex-1 break-words leading-snug">{t.text}</span>
		<button
			type="button"
			aria-label="Dismiss notification"
			class="pressable flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg"
			onclick={() => toast.dismiss(t.id)}><Icon name="x" size={14} /></button
		>
	</div>
{/snippet}

<!-- Lives directly under <body> and is never made inert, so toasts stay readable behind a dialog. -->
<div
	use:portal
	data-keep-live
	class="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4"
>
	<div role="status" aria-live="polite" class="flex flex-col items-center gap-2">
		{#each calm as t (t.id)}{@render card(t, undefined)}{/each}
	</div>
	{#each errors as t (t.id)}{@render card(t, 'alert')}{/each}
</div>
