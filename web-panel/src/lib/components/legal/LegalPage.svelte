<script lang="ts">
	// Shared shell for legal / trust pages: title, "Last updated", optional
	// summary callout, an automatic table of contents built from the h2[id]
	// headings inside `children`, and a readable prose column.
	import type { Snippet } from 'svelte';
	import { onMount, tick } from 'svelte';

	interface Props {
		title: string;
		updated?: string;
		summary?: string;
		children: Snippet;
	}
	let { title, updated = '19 November 2026', summary, children }: Props = $props();

	type Entry = { id: string; text: string };
	let article: HTMLElement | undefined = $state();
	let toc = $state<Entry[]>([]);
	let active = $state('');

	function collect() {
		if (!article) return;
		toc = Array.from(article.querySelectorAll<HTMLHeadingElement>('h2[id]')).map((h) => ({
			id: h.id,
			text: (h.textContent ?? '').trim()
		}));
	}

	onMount(() => {
		let io: IntersectionObserver | undefined;
		void tick().then(() => {
			collect();
			if (!article || typeof IntersectionObserver === 'undefined') return;
			io = new IntersectionObserver(
				(entries) => {
					for (const e of entries) if (e.isIntersecting) active = (e.target as HTMLElement).id;
				},
				{ rootMargin: '-80px 0px -70% 0px' }
			);
			article.querySelectorAll('h2[id]').forEach((h) => io!.observe(h));
		});
		return () => io?.disconnect();
	});
</script>

<div class="mx-auto w-full max-w-5xl px-6 pb-20 pt-12 sm:pt-16">
	<header class="max-w-[68ch]">
		<h1 class="text-[clamp(28px,4.5vw,40px)] font-semibold leading-tight tracking-tighter">{title}</h1>
		<p class="mt-3 text-sm text-subtle">Last updated <time>{updated}</time></p>
		{#if summary}
			<aside
				class="mt-6 rounded-lg border border-border bg-surface px-5 py-4 text-base text-muted"
				aria-label="Summary"
			>
				<p class="eyebrow mb-1.5">In short</p>
				<p>{summary}</p>
			</aside>
		{/if}
	</header>

	<div class="mt-10 lg:grid lg:grid-cols-[minmax(0,68ch)_220px] lg:justify-between lg:gap-12">
		{#if toc.length > 1}
			<nav aria-label="On this page" class="toc mb-10 lg:order-2 lg:mb-0">
				<div class="lg:sticky lg:top-24">
					<details class="group rounded-lg border border-border lg:border-0" open>
						<summary
							class="eyebrow flex cursor-pointer list-none items-center justify-between px-4 py-3 lg:pointer-events-none lg:px-0 lg:py-0 lg:pb-3"
							>On this page</summary
						>
						<ol class="space-y-1 px-4 pb-3 text-sm lg:border-l lg:border-border lg:px-0 lg:pb-0">
							{#each toc as t (t.id)}
								<li>
									<a
										href="#{t.id}"
										aria-current={active === t.id ? 'location' : undefined}
										class="block py-1 text-muted transition-colors hover:text-fg lg:-ml-px lg:border-l lg:pl-4 {active ===
										t.id
											? 'lg:border-accent text-fg'
											: 'lg:border-transparent'}">{t.text}</a
									>
								</li>
							{/each}
						</ol>
					</details>
				</div>
			</nav>
		{/if}

		<article bind:this={article} class="legal-prose min-w-0 lg:order-1">
			{@render children()}
		</article>
	</div>
</div>

<style>
	.toc summary::-webkit-details-marker {
		display: none;
	}
	.legal-prose {
		max-width: 68ch;
		font-size: 15px;
		line-height: 1.7;
		color: var(--text);
	}
	.legal-prose :global(h2) {
		margin: 2.75rem 0 0.75rem;
		font-size: 20px;
		font-weight: 600;
		line-height: 1.3;
		scroll-margin-top: 88px;
	}
	.legal-prose :global(h2:first-child) {
		margin-top: 0;
	}
	.legal-prose :global(h3) {
		margin: 1.75rem 0 0.5rem;
		font-size: 16px;
		font-weight: 600;
		line-height: 1.4;
		scroll-margin-top: 88px;
	}
	.legal-prose :global(p) {
		margin: 0 0 1rem;
		color: var(--muted);
	}
	.legal-prose :global(strong) {
		color: var(--text);
		font-weight: 600;
	}
	.legal-prose :global(ul),
	.legal-prose :global(ol) {
		margin: 0 0 1rem;
		padding-left: 1.25rem;
		color: var(--muted);
	}
	.legal-prose :global(ul) {
		list-style: disc;
	}
	.legal-prose :global(ol) {
		list-style: decimal;
	}
	.legal-prose :global(li) {
		margin: 0.35rem 0;
		padding-left: 0.25rem;
	}
	.legal-prose :global(li::marker) {
		color: var(--subtle);
	}
	.legal-prose :global(a) {
		color: var(--accent);
		text-decoration: underline;
		text-decoration-thickness: 1px;
		text-underline-offset: 3px;
	}
	.legal-prose :global(a:hover) {
		text-decoration-thickness: 2px;
	}
	.legal-prose :global(code) {
		font-family: var(--font-mono);
		font-size: 0.9em;
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--r-sm);
		padding: 0.05em 0.35em;
	}
	.legal-prose :global(hr) {
		margin: 2.5rem 0;
		border: 0;
		border-top: 1px solid var(--border);
	}
	.legal-prose :global(table) {
		display: block;
		width: 100%;
		margin: 0 0 1.25rem;
		overflow-x: auto;
		border-collapse: collapse;
		font-size: 14px;
	}
	.legal-prose :global(th),
	.legal-prose :global(td) {
		padding: 0.6rem 0.9rem 0.6rem 0;
		border-bottom: 1px solid var(--border);
		text-align: left;
		vertical-align: top;
		color: var(--muted);
	}
	.legal-prose :global(th) {
		color: var(--text);
		font-weight: 600;
		border-bottom-color: var(--border-strong);
		white-space: nowrap;
	}
</style>
