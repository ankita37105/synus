<script lang="ts">
	// A bot's main chat (its DM). The hub creates the DM thread the first time it is opened.
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { bots } from '$lib/state/bots.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import ChatView from '$lib/components/chat/ChatView.svelte';
	import NewChat from '$lib/components/chat/NewChat.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	const bot = $derived(bots.byId(page.params.bot ?? ''));
	const dmId = $derived(bot?.dm_thread_id ?? null);
	let opening = '';
	$effect(() => {
		const b = bot;
		if (!b || b.dm_thread_id || bots.unsupported || b.archived_at || opening === b.id) return;
		opening = b.id;
		void bots
			.dm(b.id)
			.then((t) => {
				if (!app.threads.some((x) => x.id === t.id)) app.threads = [t, ...app.threads];
			})
			.catch((e) => toast.err(e))
			.finally(() => (opening = ''));
	});
</script>

<svelte:head><title>{bot?.name ?? 'Chat'} · Synus</title></svelte:head>

{#if bot && dmId}
	{#key dmId}<ChatView threadId={dmId} {bot} />{/key}
{:else if bot && (bots.unsupported || bot.archived_at)}
	<NewChat {bot} projectId={page.url.searchParams.get('project')} />
{:else}
	<div class="flex h-full items-center justify-center text-subtle" data-testid="dm-opening"><Spinner size={18} /></div>
{/if}
