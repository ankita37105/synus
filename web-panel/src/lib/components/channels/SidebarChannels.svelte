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
	import { bots } from '$lib/state/bots.svelte';
	import { channelHref, channelRows } from '$lib/channels/rows';
	import ChannelListItem from '$lib/components/bots/ChannelListItem.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import NewChannelModal from './NewChannelModal.svelte';

	interface Props {
		onnavigate?: () => void;
		/** collapsed rail: stacked-avatar buttons only */
		compact?: boolean;
	}
	let { onnavigate, compact = false }: Props = $props();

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
			preview: (id) => {
				const m = [...(live.messages[id] ?? [])].reverse().find((x) => x.role !== 'system' && x.content.trim());
				if (!m) return undefined;
				// "<Bot>: last message", as the speaker leads the line in a group
				const who = m.role === 'user' ? 'You' : bots.byId(m.author_bot_id)?.name;
				return who ? `${who}: ${m.content}` : m.content;
			}
		})
	);

	let open = $state(true);
	let creating = $state(false);
</script>

{#if channels.loaded && compact}
	<div class="flex w-full flex-col items-center gap-1 border-t border-border pt-2" data-testid="sidebar-channels">
		{#each rows as c (c.id)}
			<ChannelListItem compact channel={c} href={channelHref(c.id)} selected={page.params.id === c.id} onclick={onnavigate} />
		{/each}
	</div>
{:else if channels.loaded}
	<div class="mt-2 flex flex-col border-t border-border pt-2" data-testid="sidebar-channels">
		<h2 class="flex items-center gap-1 pr-1 text-meta font-medium text-muted">
			<button
				type="button"
				class="pressable flex min-h-8 min-w-0 flex-1 items-center gap-1.5 rounded-ctl px-2 text-left hover:text-fg coarse:min-h-11"
				style="font:inherit"
				aria-expanded={rows.length ? open : undefined}
				aria-controls={rows.length ? 'sb-channels-body' : undefined}
				title={rows.length ? undefined : 'Put a few bots in one room'}
				onclick={() => (rows.length ? (open = !open) : (creating = true))}
			>
				<Icon name="chevron-down" size={14} class="shrink-0 text-subtle transition-transform motion-reduce:transition-none {open && rows.length ? '' : '-rotate-90'}" />
				Channels
				<span class="tabular-nums text-subtle">{rows.length}</span>
			</button>
			<button
				type="button"
				class="pressable grid h-7 w-7 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-full text-subtle hover:bg-hover hover:text-fg"
				aria-label="New channel"
				data-testid="new-channel-open"
				onclick={() => (creating = true)}
			>
				<Icon name="plus" size={13} />
			</button>
		</h2>
		{#if rows.length}
			<div id="sb-channels-body" class="space-y-px pb-1" hidden={!open}>
				{#each rows as c (c.id)}
					<ChannelListItem channel={c} href={channelHref(c.id)} selected={page.params.id === c.id} onclick={onnavigate} />
				{/each}
			</div>
		{/if}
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
