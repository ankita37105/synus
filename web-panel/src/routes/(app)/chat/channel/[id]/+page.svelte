<script lang="ts">
	// A channel: a group chat of up to 6 bots (docs/specs/PHASE3-BOT-MESSAGING.md section 6).
	// Header (ChannelHeader) with a members toggle; the members panel (ChannelMembers: add, remove,
	// make lead); the timeline (user messages, each bot's answer under its name, system lines); and
	// the composer with @mentions of the members. "@handle" routes a message to that bot, no mention
	// goes to the lead. Built standalone so the Phase 1 shell can host it.
	import { onMount, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import { api, ApiError } from '$lib/api';
	import { channelsApi, memberBot, systemLineOf, CHANNEL_CAP, type Channel } from '$lib/api/channels';
	import type { BotSummary, ChannelSummary } from '$lib/bots/types';
	import type { Message, SendPayload } from '$lib/api/types';
	import { live } from '$lib/state/live.svelte';
	import { sendInThread } from '$lib/state/chat';
	import { toast } from '$lib/state/toast.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import { botDirectory, channels } from '$lib/state/channels.svelte';
	import { channelRow } from '$lib/channels/rows';
	import ChannelHeader from '$lib/components/channels/ChannelHeader.svelte';
	import ChannelMembers from '$lib/components/channels/ChannelMembers.svelte';
	import { systemMetaOf } from '$lib/api/systemMeta';
	import SystemTimelineLine from '$lib/components/cards/SystemTimelineLine.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import MessageBubble from '$lib/components/MessageBubble.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Input from '$lib/components/Input.svelte';
	import Button from '$lib/components/Button.svelte';
	import { app } from '$lib/state/app.svelte';
	import { errMessage } from '$lib/api/client';
	import { focusables, portal, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';

	const id = $derived(page.params.id ?? '');
	let channel = $state<Channel | null>(null);
	let loading = $state(true);
	let notFound = $state(false);
	let membersOpen = $state(false);
	// phones: the members list is a modal sheet (focus moves in, Tab stays inside, Escape closes, focus goes back)
	let sheetHost = $state<HTMLElement | null>(null);
	let sheetEl = $state<HTMLElement | null>(null);
	let desktop = $state(typeof matchMedia === 'function' ? matchMedia('(min-width: 1024px)').matches : true);
	onMount(() => {
		if (typeof matchMedia !== 'function') return;
		const mq = matchMedia('(min-width: 1024px)');
		const on = () => (desktop = mq.matches);
		on();
		mq.addEventListener?.('change', on);
		return () => mq.removeEventListener?.('change', on);
	});

	$effect(() => {
		if (desktop || !membersOpen || !sheetHost) return;
		const host = sheetHost;
		const prev = document.activeElement as HTMLElement | null;
		registerModal(host);
		queueMicrotask(() => (sheetEl ? (focusables(sheetEl)[0] ?? sheetEl) : host).focus());
		return () => {
			unregisterModal(host);
			prev?.focus?.();
		};
	});
	function onSheetKey(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.stopPropagation();
			membersOpen = false;
			return;
		}
		trapTab(e, sheetEl);
	}

	const messages = $derived(live.messages[id] ?? []);
	const tasks = $derived(Object.values(live.tasks).filter((t) => t.thread_id === id));
	const running = $derived(tasks.some((t) => t.status === 'running' || t.status === 'queued' || t.status === 'waiting'));
	const members = $derived(channel?.members.map(memberBot) ?? []);
	const summary = $derived<ChannelSummary | null>(channel ? channelRow(channel) : null);
	const bench = $derived<BotSummary[]>(botDirectory.list);
	const leadId = $derived(channel?.lead_bot_id ?? null);
	const lead = $derived(members.find((m) => m.id === leadId));

	async function load(threadId: string) {
		loading = !live.messages[threadId];
		notFound = false;
		void botDirectory.load();
		try {
			const [c, msgs] = await Promise.all([channelsApi.get(threadId), api.messages(threadId)]);
			if (id !== threadId) return;
			channel = c;
			channels.upsert(c);
			live.mergeMessages(threadId, msgs);
		} catch (e) {
			if (e instanceof ApiError && e.status === 404) notFound = true;
			else toast.err(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		const current = id;
		if (current) untrack(() => void load(current));
	});
	// the channel's roster changes come in as joined/left/lead lines: refetch it then
	const rosterSig = $derived(
		messages
			.filter((m) => {
				const l = systemLineOf(m)?.line;
				return l === 'joined' || l === 'left' || l === 'lead';
			})
			.map((m) => m.id)
			.join(',')
	);
	let seenRoster = '';
	$effect(() => {
		const sig = rosterSig;
		const threadId = id;
		untrack(() => {
			if (!channel || sig === seenRoster) return;
			const first = !seenRoster;
			seenRoster = sig;
			if (first) return;
			void channelsApi
				.get(threadId)
				.then((c) => {
					if (id !== threadId) return;
					channel = c;
					channels.upsert(c);
				})
				.catch(() => {});
		});
	});
	// read while open
	$effect(() => {
		const threadId = id;
		void messages.length;
		untrack(() => {
			unread.active = threadId;
			void unread.markRead(threadId);
		});
		return () => {
			if (unread.active === threadId) unread.active = null;
		};
	});

	async function roster(run: () => Promise<Channel>) {
		try {
			const c = await run();
			channel = c;
			channels.upsert(c);
		} catch (e) {
			toast.err(e);
		}
	}
	const add = (b: BotSummary) => roster(() => channelsApi.addMember(id, b.id));
	const remove = (b: BotSummary) => roster(() => channelsApi.removeMember(id, b.id));
	const setLead = (b: BotSummary) => roster(() => channelsApi.setLead(id, b.id));

	// ---- rename (PATCH /api/channels/{id}) ----
	let renaming = $state(false);
	let renameName = $state('');
	let renameBusy = $state(false);
	let renameErr = $state('');
	function openRename() {
		renameName = channel?.name ?? '';
		renameErr = '';
		renaming = true;
	}
	async function saveRename(e?: Event) {
		e?.preventDefault();
		const name = renameName.trim();
		if (!name) {
			renameErr = 'Give the channel a name.';
			return;
		}
		renameBusy = true;
		try {
			const c = await channelsApi.rename(id, name);
			channel = c;
			channels.upsert(c);
			app.refreshThreadsSoon();
			renaming = false;
		} catch (err) {
			renameErr = errMessage(err);
		} finally {
			renameBusy = false;
		}
	}

	// who wrote an answer: the member, or any bot the directory knows
	function author(m: Message): { name: string; look: BotSummary['look'] } | null {
		if (m.role !== 'assistant') return null;
		const bid = m.author_bot_id;
		if (!bid) return lead ? { name: lead.name, look: lead.look } : null;
		const b = members.find((x) => x.id === bid) ?? botDirectory.byId(bid);
		return b ? { name: b.name, look: b.look } : botDirectory.chip(bid);
	}

	let scroller = $state<HTMLDivElement | null>(null);
	let stick = true;
	$effect(() => {
		void messages.length;
		void messages.at(-1)?.content.length;
		if (!stick) return;
		void tick().then(() => scroller?.scrollTo({ top: scroller.scrollHeight }));
	});
	function onscroll() {
		if (!scroller) return;
		stick = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 140;
	}

	async function send(p: SendPayload) {
		stick = true;
		return sendInThread(id, p);
	}
	async function stop() {
		await Promise.all(
			tasks
				.filter((t) => t.status === 'running' || t.status === 'queued' || t.status === 'waiting')
				.map((t) => api.stopTask(t.id).catch((e) => toast.err(e)))
		);
	}

	let composer = $state<Composer | null>(null);
	onMount(() => composer?.focus());

	const headBtn =
		'pressable inline-flex h-8 coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full border border-border px-3 text-xs text-muted hover:border-border-strong hover:bg-hover hover:text-fg';
	const mentionBots = $derived(members);
</script>

<svelte:head><title>{channel ? `#${channel.name}` : 'Channel'} · Synus</title></svelte:head>

{#snippet membersPanel()}
	<ChannelMembers {members} {bench} {leadId} cap={CHANNEL_CAP} onadd={add} onremove={remove} onsetlead={setLead} />
{/snippet}

<div class="flex h-full" data-testid="channel-page">
	<div class="flex h-full min-w-0 flex-1 flex-col">
		{#if summary}
			<ChannelHeader channel={summary} {leadId} compact={!desktop} ontitleclick={() => (membersOpen = !membersOpen)}>
				{#snippet actions()}
					<button
						type="button"
						class={headBtn}
						aria-label="Rename channel"
						title="Rename channel"
						data-testid="channel-rename"
						onclick={openRename}
					>
						<Icon name="compose" size={12} /> <span class="hidden sm:inline">Rename</span>
					</button>
					<button
						type="button"
						class="{headBtn} {membersOpen ? 'border-border-strong bg-raised !text-fg' : ''}"
						aria-pressed={membersOpen}
						data-testid="channel-members-toggle"
						onclick={() => (membersOpen = !membersOpen)}
					>
						<Icon name="users" size={12} /> <span class="sr-only sm:not-sr-only">Members</span><span class="tabular-nums text-subtle">{members.length}</span>
					</button>
				{/snippet}
			</ChannelHeader>
		{:else}
			<header class="flex h-12 shrink-0 items-center px-5"><h1 class="text-label text-muted">Channel</h1></header>
		{/if}

		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<div bind:this={scroller} {onscroll} tabindex="0" role="region" aria-label="Conversation" class="min-h-0 flex-1 overflow-y-auto">
			<div class="mx-auto w-full max-w-col space-y-5 px-5 pb-10 pt-6">
				{#if loading}
					<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
				{:else if notFound}
					<EmptyState icon="users" title="Channel not found" body="It may have been deleted. Start a new one from the sidebar." />
				{:else}
					{#if !messages.length && channel}
						<p class="py-10 text-center text-sm text-subtle" data-testid="channel-empty">
							{lead ? `${lead.name} answers when you don't name anyone. Type @ to talk to a specific bot.` : 'Add a bot to start.'}
						</p>
					{/if}
					{#each messages as m (m.id)}
						{#if m.role === 'user'}
							<MessageBubble message={m} />
						{:else if systemMetaOf(m)?.kind === 'bot'}
							<SystemTimelineLine message={m} />
						{:else if m.role === 'assistant'}
							{@const who = author(m)}
							<div data-testid="channel-reply" data-author-bot-id={m.author_bot_id ?? ''}>
								{#if who}
									<p class="mb-1 flex items-center gap-1.5 text-micro text-muted">
										<span aria-hidden="true"><BotAvatar look={who.look} size={16} /></span>
										<span class="font-medium" data-testid="channel-reply-author">{who.name}</span>
									</p>
								{/if}
								<MessageBubble message={m} />
							</div>
						{/if}
					{/each}
				{/if}
			</div>
		</div>

		<div class="shrink-0 px-5 pb-4 pt-2">
			<div class="mx-auto w-full max-w-col">
				<Composer
					bind:this={composer}
					projectLocked
					projectId={null}
					threadId={id}
					{running}
					onsend={send}
					onstop={stop}
					{mentionBots}
					placeholder={lead ? `Message #${channel?.name ?? 'channel'} — @ to pick a bot, ${lead.name} answers otherwise` : 'Message the channel'}
				/>
			</div>
		</div>
	</div>

	{#if membersOpen && channel}
		{#if desktop}
			<aside class="flex h-full w-80 shrink-0 flex-col overflow-y-auto border-l border-border bg-bg p-3" aria-label="Channel members" data-testid="channel-members-panel">
				{@render membersPanel()}
			</aside>
		{:else}
			<div bind:this={sheetHost} use:portal class="fixed inset-0 z-modal flex flex-col justify-end" data-testid="channel-members-panel">
				<button type="button" class="absolute inset-0 bg-overlay" aria-hidden="true" tabindex="-1" onclick={() => (membersOpen = false)}></button>
				<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
				<div
					bind:this={sheetEl}
					role="dialog"
					aria-modal="true"
					aria-label="Channel members"
					tabindex="-1"
					class="relative max-h-[85dvh] overflow-y-auto rounded-t-xl border-t border-border bg-bg p-3 shadow-pop outline-none"
					onkeydown={onSheetKey}
				>
					<div class="flex justify-end">
						<button
							type="button"
							class="pressable grid h-11 w-11 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
							aria-label="Close members"
							data-testid="channel-members-close"
							onclick={() => (membersOpen = false)}><Icon name="x" size={16} /></button
						>
					</div>
					{@render membersPanel()}
				</div>
			</div>
		{/if}
	{/if}
</div>

<Modal open={renaming} title="Rename channel" width="max-w-sm" onclose={() => (renaming = false)}>
	<form onsubmit={saveRename} novalidate>
		<Input label="Name" bind:value={renameName} required autocomplete="off" error={renameErr || undefined} />
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Save</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (renaming = false)}>Cancel</Button>
		<Button variant="primary" loading={renameBusy} onclick={() => saveRename()}>Save</Button>
	{/snippet}
</Modal>
