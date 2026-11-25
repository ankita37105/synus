<script lang="ts">
	// User messages: a calm right-aligned bubble (soft fill, no border). Assistant replies: plain
	// markdown text with no frame, and a quiet action row (copy, retry) that fades in on hover
	// on pointer devices and stays visible on touch.
	import type { Message } from '$lib/api/types';
	import { toast } from '$lib/state/toast.svelte';
	import { live } from '$lib/state/live.svelte';
	import Markdown from './Markdown.svelte';
	import Icon from './Icon.svelte';
	import ImageThumb from './ImageThumb.svelte';
	import RoutineSystemLine from './routines/RoutineSystemLine.svelte';
	import { systemMetaOf } from '$lib/api/systemMeta';
	import { isImage } from '$lib/util/files';
	import { bots, botLook } from '$lib/state/bots.svelte';
	import BotAvatar from './bots/BotAvatar.svelte';
	import { botDirectory } from '$lib/state/channels.svelte';

	interface Props {
		message: Message;
		onretry?: () => void;
		canRetry?: boolean;
	}
	let { message, onretry, canRetry = false }: Props = $props();
	let copied = $state(false);
	// a message another bot sent this one (bot-to-bot): stored as role user, written by a bot
	const fromBot = $derived(message.role === 'user' && message.author_kind === 'bot' ? bots.byId(message.author_bot_id) : undefined);
	const fromBotUnknown = $derived(message.role === 'user' && message.author_kind === 'bot' && !fromBot);
	// an archived bot is not in the live list: its name comes from the directory (archived included)
	const fromChip = $derived(fromBotUnknown && message.author_bot_id ? botDirectory.byId(message.author_bot_id) : undefined);
	$effect(() => {
		if (fromBotUnknown) void botDirectory.load();
	});
	let traceOpen = $state(false);

	// reasoning trace (transient, only while this session received it) and the empty-reply states
	const thinking = $derived(live.thinking[message.id] ?? '');
	const empty = $derived(!message.content.trim());
	const taskError = $derived.by(() => {
		const t = message.task_id ? live.tasks[message.task_id] : undefined;
		return t?.status === 'failed' ? (t.error ?? '') : '';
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
	<div class="rise flex justify-start gap-2.5" data-testid="bot-message-in" data-author-bot-id={message.author_bot_id ?? ''}>
		{#if fromBot}<BotAvatar look={botLook(fromBot)} size="sm" />{:else if fromChip}<BotAvatar look={fromChip.look} size="sm" />{/if}
		<div class="min-w-0 max-w-[80%]">
			<p class="mb-1 text-micro text-subtle">From {fromBot ? fromBot.name : (fromChip?.name ?? 'another bot')}</p>
			<div class="break-words rounded-island rounded-tl-md border border-border bg-bubble-bot px-4 py-2.5 text-base leading-relaxed text-fg">
				<p class="whitespace-pre-wrap">{message.content}</p>
			</div>
		</div>
	</div>
{:else if message.role === 'user'}
	<div class="rise flex justify-end">
		<div class="max-w-[80%] break-words rounded-island rounded-br-md bg-surface px-4 py-2.5 text-base leading-relaxed text-fg" data-testid="user-bubble">
			{#if parts.text}<p class="whitespace-pre-wrap">{parts.text}</p>{/if}
			{#if parts.files.length}
				<div class="flex flex-wrap items-start gap-1.5 {parts.text ? 'mt-2' : ''}">
					{#each parts.files as f (f.id)}
						{#if isImage(f.name)}
							<span data-testid="message-attachment" data-kind="image"><ImageThumb id={f.id} name={f.name} /></span>
						{:else}
							<span class="inline-flex max-w-full items-center gap-1.5 rounded-full bg-raised px-2.5 py-0.5 text-sm text-fg-2" data-testid="message-attachment">
								<Icon name="file" size={13} class="shrink-0 text-subtle" />
								<span class="truncate">{f.name}</span>
							</span>
						{/if}
					{/each}
				</div>
			{/if}
		</div>
	</div>
{:else if message.role === 'system'}
	{#if systemMetaOf(message)?.kind === 'routine'}
		<RoutineSystemLine {message} />
	{:else}
		<p class="text-center text-sm text-subtle">{message.content}</p>
	{/if}
{:else}
	<div class="group rise text-base" data-testid="assistant-reply">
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
					<pre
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
			<div class="-ml-2 mt-2 flex gap-0.5">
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
			{#if !thinking}<span class="inline-block h-4 w-[2px] translate-y-[3px] bg-accent" style="animation: pulse-dot 1s ease-in-out infinite" aria-hidden="true"></span>{/if}
		{:else}
			<Markdown source={message.content} />
		{/if}
		{#if empty}
			<!-- placeholder states above carry their own actions -->
		{:else if message.streaming}
			<span class="ml-0.5 inline-block h-4 w-[2px] translate-y-[3px] bg-accent" style="animation: pulse-dot 1s ease-in-out infinite" aria-hidden="true"></span>
		{:else}
			<div class="-ml-2 mt-1.5 flex gap-0.5 transition-opacity duration-fast [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100 {copied ? '!opacity-100' : ''}" data-testid="reply-actions">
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
		{/if}
	</div>
{/if}
