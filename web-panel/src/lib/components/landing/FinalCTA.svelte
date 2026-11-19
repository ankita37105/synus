<script lang="ts">
	import { app } from '$lib/state/app.svelte';
	import Button from '$lib/components/Button.svelte';

	const uid = $props.id();
</script>

<section class="cta relative isolate overflow-hidden" aria-labelledby="{uid}-title">
	<div class="mx-auto w-full max-w-5xl px-6 py-24 sm:py-28">
		<div class="cta-card relative isolate overflow-hidden rounded-xl border border-border bg-surface px-6 py-16 text-center sm:px-12 sm:py-20">
			<div class="cta-glow pointer-events-none absolute inset-0 -z-10" aria-hidden="true"></div>
			<svg class="cta-grid pointer-events-none absolute inset-0 -z-10 h-full w-full text-border" aria-hidden="true">
				<defs>
					<pattern id="{uid}-grid" width="32" height="32" patternUnits="userSpaceOnUse">
						<path d="M32 0H0V32" fill="none" stroke="currentColor" stroke-width="1" />
					</pattern>
				</defs>
				<rect width="100%" height="100%" fill="url(#{uid}-grid)" />
			</svg>

			<span class="cta-dot mx-auto block h-3 w-3 rounded-full bg-accent" aria-hidden="true"></span>
			<h2 id="{uid}-title" class="mx-auto mt-7 max-w-xl text-[clamp(30px,5vw,48px)] font-semibold leading-[1.05] tracking-tighter">
				Meet your agent.<br /><span class="text-muted">Start in a minute.</span>
			</h2>
			<p class="mx-auto mt-5 max-w-md text-[16px] leading-relaxed text-muted">
				Free. Bring your own model key and chat in the browser, then connect your own server when
				you want it working around the clock.
			</p>
			<div class="mt-9 flex flex-wrap items-center justify-center gap-3">
				{#if app.status === 'authed'}
					<Button href="/chat" variant="primary" size="lg" round>Open Synus</Button>
				{:else}
					<Button href="/signup" variant="primary" size="lg" round>Get started free</Button>
					<Button href="/login" variant="ghost" size="lg" round>Log in</Button>
				{/if}
			</div>
			<p class="mt-6 text-xs text-subtle">No server needed to start · No card required</p>
		</div>
	</div>
</section>

<style>
	.cta-glow {
		background:
			radial-gradient(50% 60% at 50% 0%, var(--accent-soft), transparent 70%),
			radial-gradient(40% 50% at 50% 110%, var(--accent-soft), transparent 70%);
	}
	.cta-grid {
		opacity: 0.45;
		mask-image: radial-gradient(60% 70% at 50% 40%, #000, transparent 80%);
		-webkit-mask-image: radial-gradient(60% 70% at 50% 40%, #000, transparent 80%);
	}
	.cta-dot {
		box-shadow: 0 0 0 6px var(--accent-soft);
		animation: cta-breathe 3.2s ease-in-out infinite;
	}
	@keyframes cta-breathe {
		0%,
		100% {
			box-shadow: 0 0 0 6px var(--accent-soft);
		}
		50% {
			box-shadow: 0 0 0 12px transparent;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.cta-dot {
			animation: none;
		}
	}
</style>
