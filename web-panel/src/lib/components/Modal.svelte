<script lang="ts">
	import type { Snippet } from 'svelte';
	import { fade, fly } from 'svelte/transition';
	import Icon from './Icon.svelte';

	interface Props {
		open: boolean;
		title: string;
		description?: string;
		width?: string;
		onclose: () => void;
		children?: Snippet;
		footer?: Snippet;
	}
	let { open, title, description, width = 'max-w-lg', onclose, children, footer }: Props = $props();

	let panel = $state<HTMLDivElement | null>(null);
	let previous: HTMLElement | null = null;

	$effect(() => {
		if (open) {
			previous = document.activeElement as HTMLElement | null;
			queueMicrotask(() => {
				const focusable = panel?.querySelector<HTMLElement>(
					'input,textarea,select,button:not([data-close])'
				);
				(focusable ?? panel)?.focus();
			});
			return () => previous?.focus?.();
		}
	});

	function onkey(e: KeyboardEvent) {
		if (!open) return;
		if (e.key === 'Escape') {
			e.stopPropagation();
			onclose();
		}
		if (e.key === 'Tab' && panel) {
			const els = [
				...panel.querySelectorAll<HTMLElement>(
					'a[href],button:not([disabled]),input:not([disabled]),textarea,select,[tabindex]:not([tabindex="-1"])'
				)
			];
			const first = els[0];
			const last = els[els.length - 1];
			if (!first || !last) return;
			if (e.shiftKey && document.activeElement === first) {
				e.preventDefault();
				last.focus();
			} else if (!e.shiftKey && document.activeElement === last) {
				e.preventDefault();
				first.focus();
			}
		}
	}
</script>

<svelte:window onkeydown={onkey} />

{#if open}
	<div class="fixed inset-0 z-50 flex items-end justify-center p-0 sm:items-center sm:p-6">
		<button
			type="button"
			tabindex="-1"
			aria-label="Close dialog"
			class="absolute inset-0 cursor-default"
			style="background: var(--overlay)"
			onclick={onclose}
			transition:fade={{ duration: 150 }}
		></button>
		<div
			bind:this={panel}
			role="dialog"
			aria-modal="true"
			aria-label={title}
			tabindex="-1"
			class="relative flex max-h-[92vh] w-full {width} flex-col rounded-t-xl border border-border bg-bg shadow-pop outline-none sm:rounded-xl"
			transition:fly={{ y: 12, duration: 180 }}
		>
			<header class="flex items-start justify-between gap-4 px-6 pb-2 pt-5">
				<div class="min-w-0">
					<h2 class="text-title">{title}</h2>
					{#if description}<p class="mt-1 text-sm text-muted">{description}</p>{/if}
				</div>
				<button
					type="button"
					data-close
					aria-label="Close"
					class="pressable -mr-2 -mt-1 flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
					onclick={onclose}><Icon name="x" size={16} /></button
				>
			</header>
			<div class="min-h-0 flex-1 overflow-y-auto px-6 py-3">{@render children?.()}</div>
			{#if footer}
				<footer class="flex items-center justify-end gap-2 border-t border-border px-6 py-4">
					{@render footer()}
				</footer>
			{/if}
		</div>
	</div>
{/if}
