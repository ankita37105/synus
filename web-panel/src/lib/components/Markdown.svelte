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
	/* Reply text: calm, readable, no boxes around plain prose. Code and tables get a quiet
	 * surface so they read as data; tables scroll sideways instead of squeezing. */
	.md {
		overflow-wrap: anywhere;
		color: var(--text-2, var(--text));
		line-height: 1.7;
	}
	.md :global(> * + *) {
		margin-top: 0.85em;
	}
	.md :global(strong) {
		color: var(--text);
		font-weight: var(--fw-strong, 650);
	}
	.md :global(h1),
	.md :global(h2),
	.md :global(h3),
	.md :global(h4),
	.md :global(h5) {
		color: var(--text);
		font-weight: 600;
		line-height: 1.35;
		letter-spacing: -0.01em;
		margin-top: 1.5em;
	}
	.md :global(> h1:first-child),
	.md :global(> h2:first-child),
	.md :global(> h3:first-child) {
		margin-top: 0;
	}
	.md :global(h1) {
		font-size: 1.3em;
	}
	.md :global(h2) {
		font-size: 1.18em;
	}
	.md :global(h3) {
		font-size: 1.06em;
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
		margin-top: 0.35em;
	}
	.md :global(li::marker) {
		color: var(--subtle);
	}
	.md :global(a) {
		color: var(--accent);
		text-underline-offset: 3px;
		text-decoration-thickness: 1px;
	}
	.md :global(a:hover) {
		text-decoration: underline;
	}
	.md :global(hr) {
		border: 0;
		border-top: 1px solid var(--border);
		margin-block: 1.4em;
	}
	.md :global(blockquote) {
		border-left: 2px solid var(--border-strong);
		padding-left: 1em;
		color: var(--muted);
	}
	.md :global(.md-code) {
		font-family: var(--font-mono);
		font-size: 0.86em;
		padding: 0.1em 0.38em;
		border-radius: var(--r-sm);
		background: var(--raised);
		color: var(--text);
		letter-spacing: 0;
	}
	.md :global(.md-codeblock) {
		border: 1px solid var(--border);
		border-radius: var(--r-card, var(--r-md));
		background: var(--sidebar, var(--surface));
		overflow: hidden;
	}
	.md :global(.md-codebar) {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 0.3rem 0.4rem 0.3rem 0.9rem;
		border-bottom: 1px solid var(--border);
		font-family: var(--font-mono);
		font-size: 12px;
		color: var(--subtle);
		letter-spacing: 0;
	}
	.md :global(.md-codebar button) {
		font: inherit;
		font-family: var(--font-sans);
		color: var(--muted);
		padding: 0.15rem 0.6rem;
		border-radius: var(--r-full);
		cursor: pointer;
		min-height: var(--md-copy-min, 0);
		background: none;
		border: 0;
		transition: background-color var(--dur) var(--ease);
	}
	@media (pointer: coarse) {
		.md :global(.md-codebar button) {
			--md-copy-min: 44px;
			min-width: 44px;
		}
	}
	.md :global(.md-codebar button:hover) {
		background: var(--hover);
		color: var(--text);
	}
	.md :global(.md-codebar button:focus-visible) {
		outline: 2px solid var(--ring);
		outline-offset: 1px;
	}
	.md :global(pre) {
		margin: 0;
		padding: 0.85rem 1rem;
		overflow-x: auto;
		font-family: var(--font-mono);
		font-size: 13px;
		line-height: 1.65;
		letter-spacing: 0;
		color: var(--text);
		tab-size: 4;
	}
	.md :global(.md-table) {
		overflow-x: auto;
		border: 1px solid var(--border);
		border-radius: var(--r-card, var(--r-md));
	}
	.md :global(table) {
		border-collapse: collapse;
		width: 100%;
		font-size: 0.93em;
		font-variant-numeric: tabular-nums;
		line-height: 1.5;
	}
	.md :global(th),
	.md :global(td) {
		padding: 0.55em 0.9em;
		text-align: left;
		vertical-align: top;
		border-bottom: 1px solid var(--border);
		overflow-wrap: normal;
		min-width: 6ch;
	}
	.md :global(tbody tr:last-child td) {
		border-bottom: 0;
	}
	.md :global(th) {
		font-weight: 600;
		font-size: 0.92em;
		color: var(--muted);
		background: var(--surface);
		white-space: nowrap;
	}
	.md :global(tbody tr:hover td) {
		background: var(--hover);
	}
</style>
