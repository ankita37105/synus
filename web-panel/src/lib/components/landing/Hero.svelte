<script lang="ts">
	import { app } from '$lib/state/app.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';

	const trust = [
		{ icon: 'key', text: 'Your own model key' },
		{ icon: 'server', text: 'No server needed, or your own VPS' },
		{ icon: 'shield', text: 'Approvals before risky actions' }
	] as const;
</script>

<section id="top" class="hero relative isolate overflow-hidden">
	<div class="hero-bg pointer-events-none absolute inset-0 -z-10" aria-hidden="true">
		<div class="hero-grid absolute inset-0"></div>
		<div class="hero-glow absolute left-1/2 top-[-18%] h-[520px] w-[820px] -translate-x-1/2 rounded-full"></div>
	</div>

	<div class="mx-auto w-full max-w-5xl px-6 pb-16 pt-20 text-center sm:pt-28">
		<p class="hero-in eyebrow inline-flex items-center gap-2 rounded-full border border-border bg-surface px-3 py-1">
			<span class="h-1.5 w-1.5 rounded-full bg-accent" aria-hidden="true"></span>
			Free · bring your own model key
		</p>

		<h1 class="hero-in mx-auto mt-7 max-w-3xl text-display tracking-tighter" style="animation-delay:60ms">
			Your own AI agent.<br />
			<span class="hero-sub-gradient">Working while you don’t.</span>
		</h1>

		<p
			class="hero-in mx-auto mt-6 max-w-xl text-[17px] leading-relaxed text-muted"
			style="animation-delay:120ms"
		>
			Chat with your own bots that run commands, deploy apps, research, write code and files, and
			sign in with your saved logins. Start in the browser, or put them on your own server to work
			around the clock.
		</p>

		<div
			class="hero-in mt-9 flex flex-wrap items-center justify-center gap-3"
			style="animation-delay:180ms"
		>
			{#if app.status === 'authed'}
				<Button href="/chat" variant="primary" size="lg" round>Open Synus</Button>
			{:else}
				<Button href="/signup" variant="primary" size="lg" round>Get started</Button>
				<Button href="/login" variant="ghost" size="lg" round>Log in</Button>
			{/if}
		</div>

		<ul
			class="hero-in mt-10 flex flex-wrap items-center justify-center gap-x-6 gap-y-2 text-sm text-subtle"
			style="animation-delay:240ms"
		>
			{#each trust as t (t.text)}
				<li class="flex items-center gap-1.5">
					<Icon name={t.icon} size={14} />
					<span>{t.text}</span>
				</li>
			{/each}
		</ul>
	</div>
</section>

<style>
	.hero-grid {
		background-image:
			linear-gradient(to right, var(--border) 1px, transparent 1px),
			linear-gradient(to bottom, var(--border) 1px, transparent 1px);
		background-size: 56px 56px;
		opacity: 0.45;
		mask-image: radial-gradient(ellipse 70% 60% at 50% 20%, #000 30%, transparent 75%);
		-webkit-mask-image: radial-gradient(ellipse 70% 60% at 50% 20%, #000 30%, transparent 75%);
	}
	.hero-glow {
		background: radial-gradient(closest-side, var(--accent-soft), transparent 70%);
		filter: blur(8px);
	}
	.hero-sub-gradient {
		background: linear-gradient(90deg, var(--text) 0%, var(--muted) 100%);
		-webkit-background-clip: text;
		background-clip: text;
		color: transparent;
	}
	.hero-in {
		animation: hero-rise 600ms var(--ease) both;
	}
	@keyframes hero-rise {
		from {
			opacity: 0;
			transform: translateY(10px);
		}
		to {
			opacity: 1;
			transform: none;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.hero-in {
			animation: none;
		}
	}
</style>
