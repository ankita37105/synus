<script lang="ts">
	// The "Channels" group of the current sidebar (Phase 3): one ChannelListItem per channel with
	// stacked member avatars, and "+" for a new channel. Hidden until the hub answers /api/channels.
	// The Phase 1 shell can drop this and render channelRows() itself.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import { channels } from '$lib/state/channels.svelte';
	import { channelHref, channelRows } from '$lib/channels/rows';
	import ChannelListItem from '$lib/components/bots/ChannelListItem.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import NewChannelModal from './NewChannelModal.svelte';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	// (re)load when the account data is in and whenever the set of channel threads changes
	const channelIds = $derived(
		app.threads
			.filter((t) => t.kind === 'channel')
			.map((t) => t.id)
			.sort()
			.join(',')
	);
	$effect(() => {
		if (!app.dataLoaded) return;
		void channelIds;
		void channels.load();
	});

	const rows = $derived(
		channelRows(channels.list, {
			unread: (id) => (page.params.id === id ? 0 : unread.count(id)),
			running: (id) =>
				Object.values(live.tasks)
					.filter((t) => t.thread_id === id && (t.status === 'running' || t.status === 'queued'))
					.map((t) => (t as { bot_id?: string }).bot_id ?? '')
					.filter(Boolean),
			preview: (id) => [...(live.messages[id] ?? [])].reverse().find((m) => m.role !== 'system' && m.content.trim())?.content
		})
	);

	let open = $state(true);
	let creating = $state(false);
</script>

{#if channels.loaded}
	<div class="mt-2 flex flex-col border-t border-border pt-2" data-testid="sidebar-channels">
		<h2 class="eyebrow flex items-center gap-1 px-2 pb-1">
			<button
				type="button"
				class="pressable flex min-w-0 flex-1 items-center gap-1.5 rounded-md px-2.5 py-0.5 coarse:min-h-11 text-left hover:text-fg"
				style="font:inherit;letter-spacing:inherit;text-transform:inherit"
				aria-expanded={open}
				aria-controls="sb-channels-body"
				onclick={() => (open = !open)}
			>
				<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {open ? 'rotate-90' : ''}" />
				Channels
			</button>
			<button
				type="button"
				class="pressable grid h-6 w-6 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-md text-subtle hover:bg-hover hover:text-fg"
				aria-label="New channel"
				data-testid="new-channel-open"
				onclick={() => (creating = true)}
			>
				<Icon name="plus" size={13} />
			</button>
		</h2>
		<div id="sb-channels-body" class="space-y-px px-2 pb-1" hidden={!open}>
			{#each rows as c (c.id)}
				<ChannelListItem channel={c} href={channelHref(c.id)} selected={page.params.id === c.id} onclick={onnavigate} />
			{:else}
				<p class="px-2.5 py-1.5 text-[13px] text-subtle">Put a few bots in one room.</p>
			{/each}
		</div>
	</div>
	<NewChannelModal
		open={creating}
		onclose={() => (creating = false)}
		oncreated={(c) => {
			creating = false;
			channels.upsert(c);
			app.refreshThreadsSoon();
			onnavigate?.();
			void goto(channelHref(c.id));
		}}
	/>
{/if}
