<script lang="ts">
	import { renderMarkdown } from '$lib/util/markdown';
	import { toast } from '$lib/state/toast.svelte';

	interface Props {
		source: string;
	}
	let { source }: Props = $props();
	const html = $derived(renderMarkdown(source));
	let announce = $state('');

	async function onclick(e: MouseEvent) {
		const btn = (e.target as HTMLElement).closest<HTMLButtonElement>('button[data-copy]');
		if (!btn) return;
		const code = btn.closest('.md-codeblock')?.querySelector('pre')?.textContent ?? '';
		try {
			await navigator.clipboard.writeText(code);
			btn.textContent = 'Copied';
			announce = 'Code copied to clipboard';
			setTimeout(() => {
				btn.textContent = 'Copy';
				announce = '';
			}, 1400);
		} catch {
			toast.err('Could not copy to the clipboard.');
		}
	}
</script>

<!-- html is produced by renderMarkdown, which escapes all input -->
<!-- svelte-ignore a11y_no_static_element_interactions, a11y_click_events_have_key_events -->
<div class="md" {onclick}>{@html html}</div>
<span class="sr-only" role="status">{announce}</span>

<style>
	.md {
		overflow-wrap: anywhere;
	}
	.md :global(> * + *) {
		margin-top: 0.85em;
	}
	.md :global(h2),
	.md :global(h3),
	.md :global(h4),
	.md :global(h5) {
		font-weight: 600;
		line-height: 1.35;
		margin-top: 1.4em;
	}
	.md :global(h2) {
		font-size: 1.2em;
	}
	.md :global(h3) {
		font-size: 1.07em;
	}
	.md :global(ul),
	.md :global(ol) {
		padding-left: 1.3em;
	}
	.md :global(ul) {
		list-style: disc;
	}
	.md :global(ol) {
		list-style: decimal;
	}
	.md :global(li + li) {
		margin-top: 0.3em;
	}
	.md :global(li::marker) {
		color: var(--subtle);
	}
	.md :global(a) {
		color: var(--accent);
		text-underline-offset: 3px;
	}
	.md :global(a:hover) {
		text-decoration: underline;
	}
	.md :global(hr) {
		border: 0;
		border-top: 1px solid var(--border);
	}
	.md :global(blockquote) {
		border-left: 2px solid var(--border-strong);
		padding-left: 1em;
		color: var(--muted);
	}
	.md :global(.md-code) {
		font-family: var(--font-mono);
		font-size: 0.86em;
		padding: 0.12em 0.4em;
		border-radius: var(--r-sm);
		background: var(--surface);
		border: 1px solid var(--border);
	}
	.md :global(.md-codeblock) {
		border: 1px solid var(--border);
		border-radius: var(--r-md);
		background: var(--surface);
		overflow: hidden;
	}
	.md :global(.md-codebar) {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 0.3rem 0.5rem 0.3rem 0.85rem;
		border-bottom: 1px solid var(--border);
		font-family: var(--font-mono);
		font-size: 12px;
		color: var(--subtle);
	}
	.md :global(.md-codebar button) {
		font: inherit;
		font-family: var(--font-sans);
		color: var(--muted);
		padding: 0.15rem 0.55rem;
		border-radius: var(--r-full);
		cursor: pointer;
		background: none;
		border: 0;
		transition: background-color var(--dur) var(--ease);
	}
	.md :global(.md-codebar button:hover) {
		background: var(--hover);
		color: var(--text);
	}
	.md :global(pre) {
		margin: 0;
		padding: 0.85rem 1rem;
		overflow-x: auto;
		font-family: var(--font-mono);
		font-size: 13px;
		line-height: 1.65;
		letter-spacing: 0;
	}
	.md :global(.md-table) {
		overflow-x: auto;
	}
	.md :global(table) {
		border-collapse: collapse;
		font-size: 0.93em;
	}
	.md :global(th),
	.md :global(td) {
		border: 1px solid var(--border);
		padding: 0.4em 0.8em;
		text-align: left;
	}
	.md :global(th) {
		font-weight: 600;
		background: var(--surface);
	}
</style>
