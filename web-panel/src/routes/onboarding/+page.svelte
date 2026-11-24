<script lang="ts">
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import ServerConnect from '$lib/components/ServerConnect.svelte';
	import ModelKeyForm from '$lib/components/ModelKeyForm.svelte';
	import AgentIdentityForm from '$lib/components/AgentIdentityForm.svelte';
	import Button from '$lib/components/Button.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Logo from '$lib/components/Logo.svelte';
	import StarterBots from '$lib/components/templates/StarterBots.svelte';

	// Every step is optional. A step is "settled" when it is done or the user skipped it; the
	// current step is the first unsettled one. When all three are settled we land in the app.
	// A server is optional: a model key stored on Synus is enough to start. A key locked to a server is
	// sealed to its public key, so that choice needs the server to exist AND be verified first.
	const hasServer = $derived(app.sealableNodes.length > 0);
	const hasKey = $derived(app.secrets.some((s) => s.kind === 'model'));
	const hasAgent = $derived(app.setup.agent);
	const done = $derived([hasServer, hasKey, hasAgent]);
	let skipped = $state<boolean[]>([false, false, false]);
	const settled = $derived(done.map((d, i) => d || skipped[i]!));
	const step = $derived(settled.findIndex((s) => !s));

	$effect(() => {
		if (app.dataLoaded && step === -1) void goto('/chat', { replaceState: true });
	});

	const steps = [
		{
			title: 'Connect your server',
			short: 'Server',
			body: 'Optional. Synus installs itself on a Linux VPS you control, and you keep root access.'
		},
		{
			title: 'Add a model key',
			short: 'Model key',
			body: 'Bring a key from any provider. Use it on Synus, or lock it to your server.'
		},
		{
			title: 'Name your agent',
			short: 'Your agent',
			body: 'Pick a name and a look. This is who you’ll be chatting with.'
		}
	];

	// moving to the next step moves focus to its heading (not on the very first step)
	let headingShown = false;
	function heading(node: HTMLElement) {
		if (headingShown) node.focus();
		headingShown = true;
	}

	function skip() {
		if (step < 0) return;
		skipped[step] = true;
	}
	async function skipAll() {
		await goto('/chat', { replaceState: true });
	}
	async function logout() {
		await app.signOut();
		await goto('/', { replaceState: true });
	}
</script>

<svelte:head><title>Set up · Synus</title></svelte:head>

<div class="flex min-h-dvh flex-col bg-bg">
	<header class="mx-auto flex h-16 w-full max-w-[560px] items-center justify-between px-6">
		<Logo size={22} />
		<span class="flex items-center gap-1">
			<button type="button" class="pressable rounded-full px-3 py-1.5 text-sm text-fg hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onclick={skipAll}>Skip setup</button>
			<button type="button" class="pressable rounded-full px-3 py-1.5 text-sm text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onclick={logout}>Log out</button>
		</span>
	</header>

	<main class="mx-auto w-full max-w-[560px] flex-1 px-6 pb-20 pt-6 sm:pt-10">
		<nav aria-label="Setup progress" class="mb-10">
			<p class="meta mb-3" aria-hidden="true">
				{#if step >= 0}Step {step + 1} of {steps.length}{:else}All set{/if}
			</p>
			<ol class="grid grid-cols-3 gap-2">
				{#each steps as s, i (s.title)}
					<li aria-current={i === step ? 'step' : undefined}>
						<div
							class="h-[3px] rounded-full transition-colors duration-slow ease-out {done[i]
								? 'bg-fg'
								: i === step
									? 'bg-accent'
									: settled[i]
										? 'bg-border-strong'
										: 'bg-raised'}"
						></div>
						<p class="mt-2 flex items-center gap-1.5 text-xs {i === step ? 'text-fg' : 'text-subtle'}">
							{#if done[i]}<Icon name="check" size={12} />{/if}
							<span>{s.short}</span>
							{#if skipped[i] && !done[i]}<span class="text-subtle">· skipped</span>{/if}
						</p>
					</li>
				{/each}
			</ol>
		</nav>

		{#if !app.dataLoaded || step < 0}
			<div class="flex justify-center py-20 text-subtle" role="status" aria-label="Loading"><Spinner size={20} /></div>
		{:else}
			{#key step}
				<section class="rise" aria-labelledby="onboarding-step-title">
					<h1 id="onboarding-step-title" use:heading tabindex="-1" class="text-title font-semibold tracking-tight outline-none">{steps[step]?.title}</h1>
					<p class="mb-8 mt-2 text-base text-muted">{steps[step]?.body}</p>

					{#if step === 0}
						<ServerConnect resume />
					{:else if step === 1}
						<ModelKeyForm noAction />
					{:else}
						<AgentIdentityForm submitLabel="Finish setup" onsaved={() => goto('/chat', { replaceState: true })} />
					{/if}

					<div class="mt-10 flex flex-wrap items-center justify-between gap-3 border-t border-border pt-5">
						<p class="text-sm text-subtle">You can finish this later in Settings.</p>
						<Button variant="ghost" onclick={skip}>Skip for now</Button>
					</div>
				</section>
			{/key}
		{/if}
	</main>

	{#if app.dataLoaded && step >= 0}
		<div class="mx-auto w-full max-w-3xl px-6 pb-20"><StarterBots class="border-t border-border pt-8" /></div>
	{/if}
</div>
