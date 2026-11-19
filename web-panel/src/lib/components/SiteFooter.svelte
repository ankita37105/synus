<script lang="ts">
	// Public site footer: landing page and every (legal) page.
	import Logo from '$lib/components/Logo.svelte';

	const groups = [
		{
			title: 'Product',
			links: [
				{ label: 'Features', href: '/#features' },
				{ label: 'How it works', href: '/#how' },
				{ label: 'Security', href: '/security' },
				{ label: 'FAQ', href: '/#faq' }
			]
		},
		{
			title: 'Company',
			links: [
				{ label: 'What Synus does', href: '/what-synus-does' },
				{ label: 'Subprocessors', href: '/subprocessors' }
			]
		},
		{
			title: 'Legal',
			links: [
				{ label: 'Privacy', href: '/privacy' },
				{ label: 'Terms', href: '/terms' },
				{ label: 'Data retention', href: '/data-retention' },
				{ label: 'Acceptable use', href: '/acceptable-use' },
				{ label: 'Cookies', href: '/cookies' }
			]
		}
	] as const;
</script>

<footer class="border-t border-border">
	<div class="mx-auto grid w-full max-w-5xl gap-10 px-6 py-12 sm:grid-cols-[1.4fr_repeat(3,1fr)]">
		<div class="max-w-xs">
			<Logo href="/" size={20} />
			<p class="mt-3 text-sm text-muted">An agent that works on your server.</p>
		</div>
		{#each groups as g (g.title)}
			<nav aria-labelledby="footer-{g.title.toLowerCase()}">
				<h2 id="footer-{g.title.toLowerCase()}" class="eyebrow mb-3">{g.title}</h2>
				<ul class="space-y-2 text-sm">
					{#each g.links as l (l.href)}
						<li>
							<a
								href={l.href}
								class="text-muted transition-colors hover:text-fg focus-visible:text-fg">{l.label}</a
							>
						</li>
					{/each}
				</ul>
			</nav>
		{/each}
	</div>
	<div class="mx-auto w-full max-w-5xl px-6 pb-10 text-xs text-subtle">© 2026 Synus</div>
</footer>
