<script lang="ts">
	// Grok-style chat: user messages are dark right-aligned pills; bot replies are soft grey rounded
	// bubbles with no per-message avatar (short plain paragraphs read as separate bubbles). A quiet
	// action row (reply, copy, retry) fades in on hover on pointer devices and stays visible on touch.
	import type { Message } from '$lib/api/types';
	import { toast } from '$lib/state/toast.svelte';
	import { live } from '$lib/state/live.svelte';
	import Markdown from './Markdown.svelte';
	import Icon from './Icon.svelte';
	import ImageThumb from './ImageThumb.svelte';
	import VoiceMemo from './cards/VoiceMemo.svelte';
	import { parseVoiceMemo } from './cards/voiceMemo';
	import RoutineSystemLine from './routines/RoutineSystemLine.svelte';
	import { systemMetaOf } from '$lib/api/systemMeta';
	import { isImage } from '$lib/util/files';
	import { bots, botLook } from '$lib/state/bots.svelte';
	import BotAvatar from './bots/BotAvatar.svelte';
	import { botDirectory } from '$lib/state/channels.svelte';
	import { splitBubbles } from '$lib/util/bubbles';
	import Menu from './Menu.svelte';
	import ReactionBar from './ReactionBar.svelte';
	import { page } from '$app/state';
	import { deepLink } from '$lib/state/deeplink.svelte';

	interface Props {
		message: Message;
		onretry?: () => void;
		canRetry?: boolean;
		/** channels: "Reply" sends the next message to the bot that wrote this answer */
		onreply?: () => void;
		replyName?: string;
		/** "Quote in reply": hands "> first lines" to the composer */
		onquote?: (text: string) => void;
		/** the run's failure was cleared from the chat (ChatView, chatFold.ts) */
		hideError?: boolean;
	}
	let { message, onretry, canRetry = false, onreply, replyName, onquote, hideError = false }: Props = $props();
	let copied = $state(false);
	let moreOpen = $state(false);
	let reactOpen = $state(false);
	// a link like /chat/x#m-<id> scrolls to this message and highlights it briefly
	let hl = $state(false);
	const anchor = $derived(`m-${message.id}`);
	// Two triggers: the URL hash (cold navigation, or a link to another message) and the deepLink
	// nonce (the palette opening a hit, also the same one twice, which leaves the hash unchanged).
	let seenNonce = deepLink.nonce;
	let seenHash = '';
	let hlTimer: ReturnType<typeof setTimeout> | undefined;
	$effect(() => {
		const hash = page.url.hash;
		const nonce = deepLink.nonce;
		const byEvent = nonce !== seenNonce && deepLink.id === anchor && deepLink.fresh;
		const byHash = hash === `#${anchor}` && hash !== seenHash;
		seenNonce = nonce;
		seenHash = hash;
		if (!byEvent && !byHash) return;
		hl = true;
		queueMicrotask(() => document.getElementById(anchor)?.scrollIntoView?.({ block: 'center' }));
		clearTimeout(hlTimer);
		hlTimer = setTimeout(() => (hl = false), 2200);
	});
	$effect(() => () => clearTimeout(hlTimer));
	const hlClass = $derived(hl ? 'rounded-xl ring-2 ring-accent/60 transition-shadow' : '');
	function quoteText(): string {
		const lines = message.content.split(NEWLINE).map((l) => l.trim()).filter(Boolean).slice(0, 3);
		const NL = String.fromCharCode(10);
		return lines.map((l) => `> ${l.length > 200 ? l.slice(0, 200) + '…' : l}`).join(NL) + NL;
	}
	async function copyLink() {
		const url = `${location.origin}${location.pathname}${location.search}#${anchor}`;
		try {
			await navigator.clipboard.writeText(url);
			toast.ok('Link copied.');
		} catch {
			toast.err('Could not copy the link.');
		}
	}
	// a message another bot sent this one (bot-to-bot): stored as role user, written by a bot
	const fromBot = $derived(message.role === 'user' && message.author_kind === 'bot' ? bots.byId(message.author_bot_id) : undefined);
	const fromBotUnknown = $derived(message.role === 'user' && message.author_kind === 'bot' && !fromBot);
	// an archived bot is not in the live list: its name comes from the directory (archived included)
	const fromChip = $derived(fromBotUnknown && message.author_bot_id ? botDirectory.byId(message.author_bot_id) : undefined);
	$effect(() => {
		if (fromBotUnknown) void botDirectory.load();
	});
	let traceOpen = $state(false);
	const bubbles = $derived(splitBubbles(message.content));

	// reasoning trace (transient, only while this session received it) and the empty-reply states
	// A reply that belongs to a task shows its reasoning inside that task's line (TaskBlock), so
	// the chat has one "Thinking…" row, not two.
	const ownedByTask = $derived(!!message.task_id && !!live.tasks[message.task_id]);
	const thinking = $derived(ownedByTask ? '' : (live.thinking[message.id] ?? ''));
	const empty = $derived(!message.content.trim());
	const taskError = $derived.by(() => {
		const t = message.task_id ? live.tasks[message.task_id] : undefined;
		return t?.status === 'failed' && !hideError ? (t.error ?? '') : '';
	});

	// attachments are sent as "[Attached file: name (file_id: id)]" lines; show them as chips
	const NEWLINE = /\r?\n/;
	const ATTACHED =/^\[Attached file: (.+) \(file_id: ([A-Za-z0-9_-]+)\)\]$/;
	const parts = $derived.by(() => {
		const files: { name: string; id: string }[] = [];
		const text: string[] = [];
		for (const line of message.content.split(NEWLINE)) {
			const m = message.role === 'user' ? ATTACHED.exec(line.trim()) : null;
			if (m) files.push({ name: m[1]!, id: m[2]! });
			else text.push(line);
		}
		return { files, text: text.join(String.fromCharCode(10)).trim() };
	});
	// a voice memo: "[Voice memo transcript]" + the transcript, with an audio attachment
	const memo = $derived(message.role === 'user' ? parseVoiceMemo(parts.text, parts.files) : null);

	async function copy() {
		try {
			await navigator.clipboard.writeText(message.content);
			copied = true;
			setTimeout(() => (copied = false), 1400);
		} catch {
			toast.err('Could not copy to the clipboard.');
		}
	}
</script>

{#if fromBot || fromBotUnknown}
	<div id={anchor} class="rise flex justify-start gap-2.5 {hlClass}" data-testid="bot-message-in" data-author-bot-id={message.author_bot_id ?? ''}>
		{#if fromBot}<BotAvatar look={botLook(fromBot)} size="sm" />{:else if fromChip}<BotAvatar look={fromChip.look} size="sm" />{/if}
		<div class="min-w-0 max-w-[80%]">
			<p class="mb-1 text-micro text-subtle">From {fromBot ? fromBot.name : (fromChip?.name ?? 'another bot')}</p>
			<div class="break-words rounded-[20px] rounded-tl-md bg-bubble-bot px-4 py-2.5 text-base leading-relaxed text-fg">
				<p class="whitespace-pre-wrap">{message.content}</p>
			</div>
		</div>
	</div>
{:else if message.role === 'user'}
	<div id={anchor} class="rise flex flex-col items-end {hlClass}">
		<div class="max-w-[85%] break-words rounded-[22px] bg-bubble-user px-4 py-2.5 text-base leading-relaxed text-on-bubble-user sm:max-w-[80%]" data-testid="user-bubble">
			{#if memo}
				<VoiceMemo id={memo.file.id} name={memo.file.name} transcript={memo.transcript} />
			{:else}
			{#if parts.text}<p class="whitespace-pre-wrap">{parts.text}</p>{/if}
			{#if parts.files.length}
				<div class="flex flex-wrap items-start gap-1.5 {parts.text ? 'mt-2' : ''}">
					{#each parts.files as f (f.id)}
						{#if isImage(f.name)}
							<span data-testid="message-attachment" data-kind="image"><ImageThumb id={f.id} name={f.name} /></span>
						{:else}
							<span class="inline-flex max-w-full items-center gap-1.5 rounded-full px-2.5 py-0.5 text-sm text-on-bubble-user" style="background: color-mix(in srgb, var(--on-bubble-user) 16%, transparent)" data-testid="message-attachment">
								<Icon name="file" size={13} class="shrink-0 opacity-70" />
								<span class="truncate">{f.name}</span>
							</span>
						{/if}
					{/each}
				</div>
			{/if}
			{/if}
		</div>
		<ReactionBar {message} showAdd={false} />
	</div>
{:else if message.role === 'system'}
	{#if systemMetaOf(message)?.kind === 'routine'}
		<RoutineSystemLine {message} />
	{:else}
		<p class="text-center text-micro text-subtle">{message.content}</p>
	{/if}
{:else}
	<div id={anchor} class="group rise text-base {hlClass}" data-testid="assistant-reply">
		{#if thinking}
			<div class="mb-2" data-testid="thinking">
				<button
					type="button"
					class="pressable flex items-center gap-1.5 text-sm coarse:min-h-11 text-subtle hover:text-fg"
					aria-expanded={traceOpen}
					aria-controls="trace-{message.id}"
					onclick={() => (traceOpen = !traceOpen)}
				>
					<Icon name="chevron-right" size={13} class="shrink-0 transition-transform {traceOpen ? 'rotate-90' : ''}" />
					{#if message.streaming && empty}<span style="animation: pulse-dot 1.4s ease-in-out infinite">Thinking…</span>{:else}Thought for a moment{/if}
				</button>
				{#if traceOpen}
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre
						tabindex="0"
						id="trace-{message.id}"
						class="mt-1.5 max-h-48 overflow-y-auto whitespace-pre-wrap break-words border-l border-border pl-3 font-mono text-xs leading-relaxed text-subtle"
						data-testid="thinking-trace"
					>{thinking}</pre>
				{/if}
			</div>
		{/if}
		{#if empty && !message.streaming}
			<p class="text-sm text-subtle" data-testid="no-response">No response</p>
			{#if taskError}<p class="mt-1 text-sm text-danger" data-testid="no-response-error">{taskError}</p>{/if}
			<div class="ml-1 mt-2 flex gap-0.5">
				{#if onreply}
					<button
						type="button"
						class="pressable flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-sm text-subtle hover:bg-hover hover:text-fg"
						onclick={onreply}
						aria-label={replyName ? `Reply to ${replyName}` : 'Reply'}
						data-testid="reply-to-bot"
					>
						<Icon name="reply" size={15} /> Reply
					</button>
				{/if}
				{#if canRetry && onretry}
					<button
						type="button"
						class="pressable flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg"
						onclick={onretry}
						aria-label="Retry"
					>
						<Icon name="retry" size={15} /> Retry
					</button>
				{/if}
			</div>
		{:else if empty && message.streaming}
			{#if !thinking && !message.task_id}<span class="inline-block h-4 w-[2px] translate-y-[3px] bg-accent" style="animation: pulse-dot 1s ease-in-out infinite" aria-hidden="true"></span>{/if}
		{:else}
			<div class="flex flex-col items-start gap-1.5" data-testid="reply-bubbles">
				{#each bubbles as b, i (i)}
					<div class="max-w-full break-words rounded-[20px] bg-bubble-bot px-4 py-2.5 leading-relaxed text-fg sm:max-w-[88%] {i === 0 ? 'rounded-tl-md' : ''}" data-testid="reply-bubble">
						<Markdown source={b} />
					</div>
				{/each}
			</div>
			<ReactionBar {message} showAdd={false} />
		{/if}
		{#if empty}
			<!-- placeholder states above carry their own actions -->
		{:else if message.streaming}
			<span class="ml-2 mt-1 inline-block h-4 w-[2px] bg-accent" style="animation: pulse-dot 1s ease-in-out infinite" aria-hidden="true"></span>
		{:else}
			<div class="ml-1 mt-1 flex gap-0.5 transition-opacity duration-fast [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100 {copied || moreOpen || reactOpen ? '!opacity-100' : ''}" data-testid="reply-actions">
				<button
					type="button"
					class="pressable flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-sm text-subtle hover:bg-hover hover:text-fg"
					onclick={copy}
					aria-label="Copy reply"
				>
					<Icon name={copied ? 'check' : 'copy'} size={15} />
					{copied ? 'Copied' : 'Copy'}
				</button>
				<span class="sr-only" role="status">{copied ? 'Copied to clipboard' : ''}</span>
				{#if onreply}
					<button
						type="button"
						class="pressable flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-sm text-subtle hover:bg-hover hover:text-fg"
						onclick={onreply}
						aria-label={replyName ? `Reply to ${replyName}` : 'Reply'}
						data-testid="reply-to-bot"
					>
						<Icon name="reply" size={15} /> Reply
					</button>
				{/if}
				{#if canRetry && onretry}
					<button
						type="button"
						class="pressable flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg"
						onclick={onretry}
						aria-label="Retry"
					>
						<Icon name="retry" size={15} /> Retry
					</button>
				{/if}
				<ReactionBar {message} showChips={false} bind:open={reactOpen} />
				<Menu bind:open={moreOpen} direction="up" width="w-52">
					{#snippet trigger({ toggle, open, controls })}
						<button
							type="button"
							class="pressable flex h-8 w-8 coarse:h-11 coarse:w-11 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg"
							onclick={toggle}
							aria-haspopup="menu"
							aria-expanded={open}
							aria-controls={controls}
							aria-label="More actions"
							data-testid="message-more"
						>
							<Icon name="more" size={16} />
						</button>
					{/snippet}
					{#snippet children({ close })}
						<button type="button" role="menuitem" class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover coarse:min-h-11" data-action="copy-text" onclick={() => { close(); void copy(); }}>
							<Icon name="copy" size={15} /> Copy text
						</button>
						{#if onquote}
							<button type="button" role="menuitem" class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover coarse:min-h-11" data-action="quote" onclick={() => { close(); onquote?.(quoteText()); }}>
								<Icon name="reply" size={15} /> Quote in reply
							</button>
						{/if}
						<button type="button" role="menuitem" class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover coarse:min-h-11" data-action="copy-link" onclick={() => { close(); void copyLink(); }}>
							<Icon name="link" size={15} /> Copy link to message
						</button>
						{#if canRetry && onretry}
							<button type="button" role="menuitem" class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover coarse:min-h-11" data-action="retry" onclick={() => { close(); onretry?.(); }}>
								<Icon name="retry" size={15} /> Retry
							</button>
						{/if}
					{/snippet}
				</Menu>
			</div>
		{/if}
	</div>
{/if}
