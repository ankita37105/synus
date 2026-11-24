<script lang="ts">
	// Wraps the composer (or a whole chat) so files dragged onto it are attached. While a file drag
	// is over it, a full-area overlay says "Drop files to attach". Text and link drags pass through.
	// Paste is handled by the textarea with pasteFiles() from ./files.ts.
	import type { Snippet } from 'svelte';
	import { filesFromTransfer, hasFiles } from './files';

	interface Props {
		onfiles: (files: File[]) => void;
		disabled?: boolean;
		/** overlay text */
		label?: string;
		/** design kit only: show the overlay */
		active?: boolean;
		class?: string;
		children: Snippet;
	}
	let { onfiles, disabled = false, label = 'Drop files to attach', active = false, class: cls = '', children }: Props = $props();

	// dragenter/leave fire for every child: count them so the overlay doesn't flicker
	let depth = $state(0);
	let announce = $state('');
	const over = $derived(active || (depth > 0 && !disabled));

	function enter(e: DragEvent) {
		if (disabled || !hasFiles(e.dataTransfer)) return;
		e.preventDefault();
		if (depth === 0) announce = label;
		depth++;
	}
	function overHandler(e: DragEvent) {
		if (disabled || !hasFiles(e.dataTransfer)) return;
		e.preventDefault();
		if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
	}
	function leave() {
		if (depth > 0) depth--;
	}
	function drop(e: DragEvent) {
		if (disabled || !hasFiles(e.dataTransfer)) return;
		e.preventDefault();
		depth = 0;
		const files = filesFromTransfer(e.dataTransfer);
		if (!files.length) return;
		announce = files.length === 1 ? `Attached ${files[0]!.name}` : `Attached ${files.length} files`;
		onfiles(files);
	}
	// a drag cancelled outside the window never sends dragleave to us
	function reset() {
		depth = 0;
	}
</script>

<svelte:window ondragend={reset} ondrop={reset} />

<div
	class="relative {cls}"
	role="group"
	aria-label="Message composer, drop files here to attach"
	data-testid="drop-zone"
	data-over={over}
	ondragenter={enter}
	ondragover={overHandler}
	ondragleave={leave}
	ondrop={drop}
>
	{@render children()}
	{#if over}
		<div
			class="pointer-events-none absolute inset-0 z-popover flex items-center justify-center rounded-island border-2 border-dashed border-border-strong bg-surface text-label text-fg"
			data-testid="drop-overlay"
			aria-hidden="true"
		>
			<span class="inline-flex items-center gap-2">
				<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 15V4M7.5 8.5 12 4l4.5 4.5M5 15v3a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3" /></svg>
				{label}
			</span>
		</div>
	{/if}
	<span class="sr-only" role="status" aria-live="polite">{announce}</span>
</div>
