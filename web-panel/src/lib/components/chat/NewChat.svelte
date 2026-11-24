<script lang="ts">
	// A fresh thread with a bot: big avatar, "What should <bot> do?", the composer and starters.
	// (The old /chat page; now /b/<bot>/new.)
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import { startThread } from '$lib/state/chat';
	import { prefill } from '$lib/state/prefill';
	import { botLook, threadHref } from '$lib/state/bots.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import SetupChecklist from '$lib/components/SetupChecklist.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import type { Bot, SendPayload } from '$lib/api/types';

	interface Props {
		bot: Bot | null;
		projectId?: string | null;
	}
	let { bot, projectId = null }: Props = $props();
	const name = $derived(bot?.name || app.agentName);

	let composer = $state<Composer | null>(null);

	const starters = [
		'Create a mobile game inspired by Tetris',
		'Set up a nightly backup of my projects folder',
		'Build a landing page and deploy it with nginx and HTTPS',
		'Research my top 5 competitors and write a short report'
	];

	async function send(p: SendPayload) {
		const id = await startThread(p, bot?.id ?? null);
		if (!id) return false;
		await goto(threadHref(bot?.id ?? 'default', id));
		return true;
	}

	onMount(() => {
		const pre = prefill.take();
		if (pre) composer?.setText(pre);
		else composer?.focus();
		const f = () => composer?.focus();
		window.addEventListener('synus:new-chat', f);
		return () => window.removeEventListener('synus:new-chat', f);
	});
</script>

<div class="flex min-h-full flex-col">
	<header class="flex h-12 shrink-0 items-center px-3 md:hidden">
		<a href="/bots" class="pressable flex h-11 w-11 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="All bots"><Icon name="chevron-left" size={18} /></a>
	</header>
	<div class="flex flex-1 flex-col items-center justify-center px-5 py-10">
		<div class="w-full max-w-col">
			<div class="rise mb-8 flex flex-col items-center text-center">
				<BotAvatar look={botLook(bot)} size={56} class="mb-5" />
				<h1 class="text-[28px] font-semibold leading-tight tracking-tighter sm:text-[32px]">
					What should {name} do?
				</h1>
				{#if bot?.label}<p class="mt-2 text-sm text-muted">{bot.label}</p>{/if}
			</div>

			<div class="mb-4 empty:hidden"><SetupChecklist /></div>

			<Composer bind:this={composer} large {projectId} onsend={send} placeholder="Describe a task for {name}" />

			<ul class="mt-6 flex flex-wrap justify-center gap-2" aria-label="Suggested tasks">
				{#each starters as s (s)}
					<li>
						<button
							type="button"
							class="pressable rounded-full border border-border px-3.5 py-1.5 text-sm text-muted hover:border-border-strong hover:bg-surface hover:text-fg"
							onclick={() => composer?.setText(s)}>{s}</button
						>
					</li>
				{/each}
			</ul>
		</div>
	</div>
</div>
