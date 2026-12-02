<script lang="ts">
	// One project in the sidebar's Projects group: a header (chevron, name, "+ New bot"), then the
	// project's bots and its chats. Helpers show up under it only while one of its runs is active.
	// The bot rows come from the parent (they share its rename / menu state); chats are plain links.
	import type { Snippet } from 'svelte';
	import type { Bot, Project, Thread } from '$lib/api/types';
	import { bots, threadHref } from '$lib/state/bots.svelte';
	import { sidebarProjects } from '$lib/state/sidebarProjects.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import Icon from '../Icon.svelte';
	import FolderHeader from '../bots/FolderHeader.svelte';

	interface Props {
		project: Project;
		/** the project's bots, in sidebar order */
		items: Bot[];
		/** the project's chats, newest first */
		chats: Thread[];
		/** renders one bot row (owned by the sidebar) */
		botRow: Snippet<[Bot]>;
		/** a search is active: every group opens */
		searching?: boolean;
		/** open by default (the open chat or bot belongs to this project) */
		openByDefault?: boolean;
		onaddbot: () => void;
		onnavigate?: () => void;
		/** items of the "..." menu on the header */
		menu?: Snippet<[{ close: () => void }]>;
		/** the helper list for a run in this project (see HelperTree) */
		helpers?: Snippet;
	}
	let { project, items, chats, botRow, searching = false, openByDefault = false, onaddbot, onnavigate, menu, helpers }: Props = $props();

	const key = $derived(`project:${project.id}`);
	const open = $derived(searching || sidebarProjects.isOpen(key, openByDefault));
	const listId = $derived(`sb-project-${project.id}`);
	const CHATS_SHOWN = 5;
	let allChats = $state(false);
	const shownChats = $derived(allChats || searching ? chats : chats.slice(0, CHATS_SHOWN));
	const botName = (t: Thread) => bots.botOf(t)?.name ?? '';
</script>

<div data-testid="project-section" data-project-id={project.id}>
	<FolderHeader
		name={project.name}
		count={items.length + chats.length}
		collapsed={!open}
		controls={listId}
		ontoggle={() => sidebarProjects.toggle(key, openByDefault)}
		onadd={onaddbot}
		addLabel="New bot in {project.name}"
		menuLabel="Options for project {project.name}"
		{menu}
	/>
	{#if open}
		<div id={listId} class="ml-2 border-l border-border pl-1">
			<ul role="list" class="flex flex-col gap-px" data-testid="project-bots">
				{#each items as b (b.id)}<li>{@render botRow(b)}</li>{/each}
			</ul>
			{#if !items.length && !chats.length}
				<p class="px-2.5 py-1.5 text-meta text-subtle" data-testid="project-empty">No bots yet</p>
			{/if}
			{#if shownChats.length}
				<ul role="list" class="mt-1 flex flex-col gap-px" data-testid="project-chats">
					{#each shownChats as t (t.id)}
						{@const n = unread.count(t.id)}
						<li>
							<a
								href={threadHref(bots.botOf(t)?.id ?? '', t.id, t.kind === 'dm')}
								onclick={onnavigate}
								class="sb-row pressable flex min-h-8 items-center gap-2 rounded-ctl px-2.5 text-[13px] text-muted hover:text-fg [@media(pointer:coarse)]:min-h-11"
								data-testid="project-chat"
								title={botName(t)}
							>
								<Icon name="chat" size={13} class="shrink-0 text-subtle" />
								<span class="min-w-0 flex-1 truncate">{t.title || 'New chat'}</span>
								{#if n > 0}<span class="rounded-full bg-accent px-1.5 text-[10px] font-semibold text-on-accent">{n > 9 ? '9+' : n}<span class="sr-only"> unread</span></span>{/if}
							</a>
						</li>
					{/each}
				</ul>
				{#if !searching && chats.length > CHATS_SHOWN}
					<button type="button" class="pressable ml-2.5 mt-0.5 min-h-8 text-meta text-subtle hover:text-fg [@media(pointer:coarse)]:min-h-11" onclick={() => (allChats = !allChats)} data-testid="project-chats-more">
						{allChats ? 'Show fewer' : `Show ${chats.length - CHATS_SHOWN} more`}
					</button>
				{/if}
			{/if}
			{@render helpers?.()}
		</div>
	{/if}
</div>
