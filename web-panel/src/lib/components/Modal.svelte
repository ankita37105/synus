<script lang="ts">
	import type { Snippet } from 'svelte';
	import { fade, fly } from 'svelte/transition';
	import { dur, isTopModal, portal, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';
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

	const uid = `m${Math.random().toString(36).slice(2, 9)}`;
	let root = $state<HTMLDivElement | null>(null);
	let panel = $state<HTMLDivElement | null>(null);
	let previous: HTMLElement | null = null;

	$effect(() => {
		if (open && root) {
			const layer = root;
			previous = document.activeElement as HTMLElement | null;
			registerModal(layer);
			queueMicrotask(() => {
				const focusable = panel?.querySelector<HTMLElement>(
					'input,textarea,select,button:not([data-close])'
				);
				(focusable ?? panel)?.focus();
			});
			return () => {
				// release the inert background first so focus can go back to where it was
				unregisterModal(layer);
				previous?.focus?.();
			};
		}
	});

	function onkey(e: KeyboardEvent) {
		// with stacked modals only the topmost one reacts
		if (!open || !isTopModal(root)) return;
		if (e.key === 'Escape') {
			e.stopPropagation();
			onclose();
		}
		trapTab(e, panel);
	}
</script>

<svelte:window onkeydown={onkey} />

{#if open}
	<!-- Moved to <body> so everything behind it can be made inert while it is open. -->
	<div
		bind:this={root}
		use:portal
		class="fixed inset-0 z-modal flex items-end justify-center p-0 sm:items-center sm:p-6"
	>
		<button
			type="button"
			tabindex="-1"
			aria-label="Close dialog"
			class="absolute inset-0 cursor-default"
			style="background: var(--overlay)"
			onclick={onclose}
			transition:fade={{ duration: dur(150) }}
		></button>
		<div
			bind:this={panel}
			role="dialog"
			aria-modal="true"
			aria-labelledby="{uid}-title"
			aria-describedby={description ? `${uid}-desc` : undefined}
			tabindex="-1"
			class="relative flex max-h-[92vh] w-full {width} flex-col rounded-t-island border border-border bg-panel shadow-pop outline-none sm:rounded-island"
			transition:fly={{ y: 12, duration: dur(180) }}
		>
			<header class="flex items-start justify-between gap-4 px-6 pb-2 pt-5">
				<div class="min-w-0">
					<h2 class="text-title" id="{uid}-title">{title}</h2>
					{#if description}<p class="mt-1 text-sm text-muted" id="{uid}-desc">{description}</p>{/if}
				</div>
				<button
					type="button"
					data-close
					aria-label="Close"
					class="pressable -mr-2 -mt-1 flex h-8 w-8 coarse:h-11 coarse:w-11 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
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
