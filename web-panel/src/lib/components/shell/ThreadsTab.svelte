<script lang="ts">
	// Right panel "Threads" tab: the bot's main chat first, then its extra threads, newest first.
	import { goto } from '$app/navigation';
	import type { Bot } from '$lib/api';
	import { bots, botHref, threadHref } from '$lib/state/bots.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import { live } from '$lib/state/live.svelte';
	import { rowTime } from '$lib/components/bots/BotListItem.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import PanelSection from './PanelSection.svelte';
	import PanelEmpty from './PanelEmpty.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import { api } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';

	interface Props {
		bot: Bot;
		/** the chat on screen */
		threadId?: string | null;
		onnavigate?: () => void;
	}
	let { bot, threadId = null, onnavigate }: Props = $props();

	const threads = $derived(bots.threadsOf(bot.id));
	const dm = $derived(threads.find((t) => t.kind === 'dm' || t.id === bot.dm_thread_id));
	const topics = $derived(threads.filter((t) => t !== dm));
	const busy = (id: string) =>
		Object.values(live.tasks).some((t) => t.thread_id === id && (t.status === 'running' || t.status === 'queued' || t.status === 'waiting'));

	let deleting = $state<{ id: string; title: string } | null>(null);
	async function remove() {
		const d = deleting;
		if (!d) return;
		try {
			await api.deleteThread(d.id);
			app.threads = app.threads.filter((t) => t.id !== d.id);
			deleting = null;
			if (threadId === d.id) void goto(botHref(bot));
		} catch (e) {
			toast.err(e);
		}
	}

	function newThread() {
		onnavigate?.();
		void goto(`${botHref(bot)}/new`);
	}
</script>

{#snippet row(id: string, title: string, preview: string | undefined, at: string | number, href: string, main: boolean)}
	{@const n = unread.count(id)}
	<li class="group relative">
		<a
			{href}
			onclick={() => onnavigate?.()}
			class="pressable flex min-h-11 items-start gap-2.5 rounded-lg px-2.5 py-2 hover:bg-hover {threadId === id ? 'bg-raised' : ''}"
			aria-current={threadId === id ? 'page' : undefined}
			data-testid="thread-row"
			data-thread-id={id}
		>
			<span class="mt-0.5 text-subtle"><Icon name={main ? 'chat' : 'layers'} size={14} /></span>
			<span class="min-w-0 flex-1">
				<span class="flex items-center gap-2">
					<span class="min-w-0 flex-1 truncate text-sm text-fg">{title}</span>
					{#if busy(id)}<Dot state="running" size={6} label="Working:" />{/if}
					<span class="shrink-0 text-micro {threadId === id ? 'text-muted' : 'text-subtle'}">{rowTime(at)}</span>
				</span>
				{#if preview}<span class="block truncate text-meta text-muted">{preview}</span>{/if}
			</span>
			{#if n}<span class="mt-0.5 rounded-full bg-accent px-1.5 text-micro text-on-accent tabular-nums" aria-label="{n} unread">{n > 9 ? '9+' : n}</span>{/if}
		</a>
		{#if !main && id}
			<button
				type="button"
				class="pressable absolute right-1 top-1 grid h-8 w-8 coarse:h-11 coarse:w-11 place-items-center rounded-full text-subtle opacity-0 hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 [@media(pointer:coarse)]:opacity-100"
				aria-label="Delete chat: {title}"
				onclick={() => (deleting = { id, title })}><Icon name="trash" size={13} /></button
			>
		{/if}
	</li>
{/snippet}

<div data-testid="threads-tab">
	<PanelSection title="Main chat">
		<ul>
			{#if dm}
				{@render row(dm.id, `Chat with ${bot.name}`, dm.last_preview, dm.updated_at, botHref(bot), true)}
			{:else}
				{@render row('', `Chat with ${bot.name}`, 'Not started yet', '', botHref(bot), true)}
			{/if}
		</ul>
	</PanelSection>
	<PanelSection title="Threads" meta={topics.length ? String(topics.length) : undefined} onadd={newThread} addLabel="New thread">
		{#if topics.length}
			<ul>
				{#each topics as t (t.id)}
					{@render row(t.id, t.title || 'Untitled', t.last_preview, t.updated_at, threadHref(bot.id, t.id), false)}
				{/each}
			</ul>
		{:else}
			<PanelEmpty icon="layers" line="No extra threads yet." hint="Start one to keep a side task out of the main chat." action={{ label: 'New thread', onclick: newThread }} />
		{/if}
	</PanelSection>
</div>

<ConfirmModal
	open={!!deleting}
	title="Delete this thread?"
	body="{deleting?.title ?? ''} and its messages are removed for good."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
