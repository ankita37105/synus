<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { startThread } from '$lib/state/chat';
	import { prefill } from '$lib/state/prefill';
	import Composer from '$lib/components/Composer.svelte';
	import type { SendPayload } from '$lib/api/types';
	import AgentAvatar from '$lib/components/AgentAvatar.svelte';
	import SetupChecklist from '$lib/components/SetupChecklist.svelte';

	// /chat?project=<id> starts a chat inside that project
	const projectId = $derived(page.url.searchParams.get('project'));

	let composer = $state<Composer | null>(null);

	const starters = [
		'Create a mobile game inspired by Tetris',
		'Set up a nightly backup of my projects folder',
		'Build a landing page and deploy it with nginx and HTTPS',
		'Research my top 5 competitors and write a short report'
	];

	async function send(p: SendPayload) {
		const id = await startThread(p);
		if (!id) return false;
		await goto(`/chat/${id}`);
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

<svelte:head><title>New chat · Synus</title></svelte:head>

<div class="flex min-h-full flex-col items-center justify-center px-5 py-10">
	<div class="w-full max-w-col">
		<div class="rise mb-8 flex flex-col items-center text-center">
			<AgentAvatar avatar={app.agent.avatar} size={56} class="mb-5" />
			<h1 class="text-[28px] font-semibold leading-tight tracking-tighter sm:text-[32px]">
				What should {app.agentName} do?
			</h1>
		</div>

		<div class="mb-4 empty:hidden"><SetupChecklist /></div>

		<Composer bind:this={composer} large {projectId} onsend={send} placeholder="Describe a task for {app.agentName}" />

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
