<script lang="ts">
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';

	const features = [
		{
			icon: 'server',
			title: 'Server optional',
			body: 'Start in the browser with your own model key. Connect a VPS when you want your agent to keep working while you sleep.'
		},
		{
			icon: 'lock',
			title: 'Your keys stay yours',
			body: 'Use your own model keys with no server at all: they are stored encrypted on Synus. Or lock them to your own server so only it can unlock them.'
		},
		{
			icon: 'activity',
			title: 'Watch it work',
			body: 'Live steps, subagents and approvals. Step in when it needs you, ignore it when it doesn’t.'
		}
	] as const;
</script>

<svelte:head><title>Synus: an agent that works on your server</title></svelte:head>

<div class="flex min-h-dvh flex-col">
	<header class="mx-auto flex h-16 w-full max-w-5xl items-center justify-between px-6">
		<a href="/" class="flex items-center gap-2.5" aria-label="Synus">
			<span class="h-2.5 w-2.5 rounded-full bg-accent"></span>
			<span class="text-[17px] font-semibold tracking-tight">Synus</span>
		</a>
		<nav class="flex items-center gap-1">
			<button
				type="button"
				class="pressable mr-1 flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="Toggle theme"
				onclick={() => theme.toggle()}><Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={16} /></button
			>
			{#if app.status === 'authed'}
				<Button href="/chat" variant="primary" size="sm">Open Synus</Button>
			{:else}
				<Button href="/login" variant="ghost" size="sm">Log in</Button>
				<Button href="/signup" variant="primary" size="sm">Sign up</Button>
			{/if}
		</nav>
	</header>

	<main class="mx-auto flex w-full max-w-5xl flex-1 flex-col justify-center px-6 py-16">
		<div class="max-w-2xl">
			<p class="eyebrow mb-5">Free · bring your own model key</p>
			<h1 class="text-display tracking-tighter">
				An agent that works<br />on your server.
			</h1>
			<p class="mt-6 max-w-lg text-[17px] leading-relaxed text-muted">
				Tell it what to build. It plans, codes, deploys and reports back, around the clock, on a
				machine you control.
			</p>
			<div class="mt-9 flex flex-wrap items-center gap-3">
				<Button href="/signup" variant="primary" size="lg" round>Get started</Button>
				<Button href="/login" variant="ghost" size="lg" round>Log in</Button>
			</div>
		</div>

		<!-- static preview of a task -->
		<div class="mt-16 max-w-xl rounded-xl border border-border bg-surface p-5" aria-hidden="true">
			<div class="ml-auto w-fit max-w-[85%] rounded-xl bg-raised px-4 py-2 text-base">
				Create a mobile game inspired by Tetris
			</div>
			<ul class="mt-5 space-y-2.5 border-l border-border pl-4 text-sm">
				<li class="flex items-center gap-2.5 text-muted"><Icon name="check" size={14} class="text-subtle" /> Planned the project</li>
				<li class="flex items-center gap-2.5 text-muted"><Icon name="check" size={14} class="text-subtle" /> Wrote the game engine and touch controls</li>
				<li class="flex items-center gap-2.5"><Dot state="running" size={7} /> <span class="shimmer">Running tests</span></li>
			</ul>
		</div>

		<ul class="mt-20 grid gap-8 sm:grid-cols-3">
			{#each features as f (f.title)}
				<li>
					<span class="mb-3 flex h-9 w-9 items-center justify-center rounded-full border border-border text-muted"><Icon name={f.icon} size={17} /></span>
					<h2 class="text-label">{f.title}</h2>
					<p class="mt-1.5 text-sm text-muted">{f.body}</p>
				</li>
			{/each}
		</ul>
	</main>

	<footer class="mx-auto w-full max-w-5xl px-6 py-8 text-sm text-subtle">© Synus</footer>
</div>
