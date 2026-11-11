<script lang="ts">
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import ServerConnect from '$lib/components/ServerConnect.svelte';
	import ModelKeyForm from '$lib/components/ModelKeyForm.svelte';
	import AgentIdentityForm from '$lib/components/AgentIdentityForm.svelte';
	import Button from '$lib/components/Button.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Icon from '$lib/components/Icon.svelte';

	// Every step is optional. A step is "settled" when it is done or the user skipped it; the
	// current step is the first unsettled one. When all three are settled we land in the app.
	// Order matters for a reason: a model key is sealed to a server's public key, so the server
	// has to exist AND be verified (key fingerprint confirmed and pinned) before a key can be added.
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
			body: 'Your agent works on a Linux VPS you control. Synus installs it for you, and you keep root access. You’ll confirm the server’s key fingerprint once, so only it can unlock your keys.'
		},
		{
			title: 'Add a model key',
			short: 'Model key',
			body: 'Bring a key from any provider. It’s encrypted here and locked to your server, so Synus can’t read it.'
		},
		{
			title: 'Name your agent',
			short: 'Your agent',
			body: 'Pick a name and a look. This is who you’ll be chatting with.'
		}
	];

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

<div class="flex min-h-dvh flex-col">
	<header class="mx-auto flex h-16 w-full max-w-xl items-center justify-between px-6">
		<span class="flex items-center gap-2.5">
			<span class="h-2.5 w-2.5 rounded-full bg-accent"></span>
			<span class="text-[17px] font-semibold tracking-tight">Synus</span>
		</span>
		<span class="flex items-center gap-1">
			<button type="button" class="pressable rounded-full px-3 py-1.5 text-sm text-fg hover:bg-hover" onclick={skipAll}>Skip setup</button>
			<button type="button" class="pressable rounded-full px-3 py-1.5 text-sm text-muted hover:bg-hover hover:text-fg" onclick={logout}>Log out</button>
		</span>
	</header>

	<main class="mx-auto w-full max-w-xl flex-1 px-6 pb-20 pt-8">
		<ol class="mb-10 flex gap-2" aria-label="Setup progress">
			{#each steps as s, i (s.title)}
				<li class="flex-1" aria-current={i === step ? 'step' : undefined}>
					<div class="h-[3px] rounded-full {settled[i] || i === step ? 'bg-fg' : 'bg-raised'} transition-colors"></div>
					<p class="mt-2 flex items-center gap-1.5 text-xs {i === step ? 'text-fg' : 'text-subtle'}">
						{#if settled[i]}<Icon name="check" size={12} />{/if}
						{i + 1}. {s.short}{#if skipped[i] && !done[i]}<span class="text-subtle"> (skipped)</span>{/if}
					</p>
				</li>
			{/each}
		</ol>

		{#if !app.dataLoaded || step < 0}
			<div class="flex justify-center py-20 text-subtle"><Spinner size={20} /></div>
		{:else}
			{#key step}
				<div class="rise">
					<h1 class="text-[26px] font-semibold leading-tight tracking-tighter">{steps[step]?.title}</h1>
					<p class="mb-8 mt-2 text-base text-muted">{steps[step]?.body}</p>

					{#if step === 0}
						<ServerConnect resume />
					{:else if step === 1}
						<ModelKeyForm noAction />
					{:else}
						<AgentIdentityForm submitLabel="Finish setup" onsaved={() => goto('/chat', { replaceState: true })} />
					{/if}

					<div class="mt-8 border-t border-border pt-5">
						<Button variant="secondary" onclick={skip}>Skip for now</Button>
						<p class="mt-2 text-sm text-subtle">You can finish this later from the setup checklist or Settings.</p>
					</div>
				</div>
			{/key}
		{/if}
	</main>
</div>
