<script lang="ts" module>
	import { dayBucket, ms } from '$lib/util/time';

	/** Sidebar time: "1:55 PM" today, "Yesterday", weekday this week, else "Mar 4". */
	export function rowTime(v: string | number | null | undefined, now = new Date()): string {
		const t = ms(v);
		if (!t) return '';
		const d = new Date(t);
		const bucket = dayBucket(t, now);
		if (bucket === 'Today') return d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
		if (bucket === 'Yesterday') return 'Yesterday';
		if (now.getTime() - t < 6 * 86_400_000) return d.toLocaleDateString([], { weekday: 'long' });
		return d.toLocaleDateString([], { month: 'short', day: 'numeric' });
	}

	/** Unread count text with the 9+ cap. */
	export function unreadText(n: number): string {
		return n > 9 ? '9+' : String(n);
	}

	export const STATUS_TEXT = {
		idle: '',
		running: 'Working',
		waiting: 'Needs you',
		error: 'Failed',
		offline: 'Offline'
	} as const;
</script>

<script lang="ts">
	// One bot row in the bot-first sidebar: avatar (status + unread), name, label chip, time,
	// one-line preview and an unread count. `compact` is the collapsed rail: avatar only.
	import type { BotSummary } from '$lib/bots/types';
	import BotAvatar from './BotAvatar.svelte';

	interface Props {
		bot: BotSummary;
		selected?: boolean;
		/** renders an <a>; otherwise a <button> when onclick is set, else a plain row */
		href?: string;
		onclick?: (e: MouseEvent) => void;
		/** rail mode: avatar only, name in the tooltip and aria-label */
		compact?: boolean;
		/** reference time for the row clock (tests / kit) */
		now?: Date;
		class?: string;
		/** inline rename: the name becomes an input (Enter saves, Escape cancels) */
		renaming?: boolean;
		onrename?: (name: string | null) => void;
		/** double-click on the name asks to rename */
		onrequestrename?: () => void;
		/** leave room on the right for an absolutely placed row-options button */
		reserveMenu?: boolean;
	}
	let { bot, selected = false, href, onclick, compact = false, now, class: cls = '', renaming = false, onrename, onrequestrename, reserveMenu = false }: Props = $props();

	let draft = $state('');
	let done = false;
	function startEdit(el: HTMLInputElement) {
		draft = bot.name;
		el.value = bot.name;
		done = false;
		el.focus();
		el.select();
	}
	function finish(save: boolean) {
		if (done) return;
		done = true;
		onrename?.(save ? draft.trim() : null);
	}
	function editKey(e: KeyboardEvent) {
		e.stopPropagation();
		if (e.key === 'Enter') {
			e.preventDefault();
			finish(true);
		} else if (e.key === 'Escape') {
			e.preventDefault();
			finish(false);
		}
	}

	const unread = $derived(Math.max(0, bot.unread ?? 0));
	const time = $derived(rowTime(bot.lastAt, now ?? new Date()));
	const offline = $derived(bot.status === 'offline');
	// while renaming the row is a plain div so the input is not nested inside a link
	const tag = $derived(renaming && !compact ? 'div' : href ? 'a' : onclick ? 'button' : 'div');
	const statusText = $derived(STATUS_TEXT[bot.status]);
	const aria = $derived(
		[bot.name, statusText, unread ? `${unreadText(unread)} unread` : ''].filter(Boolean).join(', ')
	);
</script>

{#if compact}
	<svelte:element
		this={tag}
		{href}
		type={tag === 'button' ? 'button' : undefined}
		{onclick}
		class="group pressable relative grid h-11 w-11 place-items-center rounded-card {selected
			? 'bg-active'
			: 'hover:bg-hover'} {cls}"
		aria-current={selected ? 'page' : undefined}
		aria-label={aria}
		title={bot.name}
		data-testid="bot-row"
		data-compact="true"
		data-status={bot.status}
		role={tag === 'div' ? 'group' : undefined}
	>
		<BotAvatar look={bot.look} size="md" status={bot.status} unread={unread > 0} class={offline ? 'opacity-60' : ''} />
		<span
			class="pointer-events-none absolute left-full top-1/2 z-popover ml-2 -translate-y-1/2 whitespace-nowrap rounded-ctl bg-inverse px-2 py-1 text-meta text-on-inverse opacity-0 transition-opacity duration-fast group-hover:opacity-100 group-focus-visible:opacity-100"
			aria-hidden="true">{bot.name}</span
		>
	</svelte:element>
{:else}
	<!-- svelte-ignore a11y_no_static_element_interactions -- rendered as <a> or <button>; the div variant has no click handler -->
	<svelte:element
		this={tag}
		href={tag === 'a' ? href : undefined}
		type={tag === 'button' ? 'button' : undefined}
		onclick={tag === 'div' ? undefined : onclick}
		class="pressable flex w-full min-w-0 items-center gap-3 rounded-card py-2 pl-2 text-left {reserveMenu
			? 'pr-9 [@media(pointer:coarse)]:pr-14'
			: 'pr-2'} {selected ? 'bg-active' : 'hover:bg-hover'} {cls}"
		aria-current={selected ? 'page' : undefined}
		data-testid="bot-row"
		data-status={bot.status}
		data-selected={selected || undefined}
	>
		<BotAvatar look={bot.look} size="md" status={bot.status} unread={unread > 0} class="shrink-0 {offline ? 'opacity-60' : ''}" />
		<span class="flex min-w-0 flex-1 flex-col">
			<span class="flex min-w-0 items-center gap-1.5">
				{#if renaming}
					<input
						use:startEdit
						bind:value={draft}
						aria-label="Rename {bot.name}"
						data-testid="bot-row-rename"
						maxlength="60"
						autocomplete="off"
						class="h-6 min-w-0 flex-1 rounded-ctl border border-accent bg-bg px-1.5 text-sm font-medium text-fg focus:outline-none"
						onclick={(e) => { e.preventDefault(); e.stopPropagation(); }}
						onkeydown={editKey}
						onblur={() => finish(true)}
					/>
				{:else}
					<!-- svelte-ignore a11y_no_static_element_interactions -- double-click rename is a shortcut; the bot menu has Rename -->
					<span
						class="truncate text-sm {unread ? 'font-semibold text-fg' : 'font-medium text-fg'}"
						data-testid="bot-row-name"
						ondblclick={onrequestrename ? (e) => { e.preventDefault(); onrequestrename(); } : undefined}>{bot.name}</span
					>
				{/if}
				{#if bot.label}
					<span
						class="block h-4 min-w-[2.5rem] max-w-[40%] shrink-[3] truncate rounded-full bg-raised px-1.5 text-micro leading-4 text-muted"
						data-testid="bot-row-label">{bot.label}</span
					>
				{/if}
				<span class="ml-auto shrink-0 pl-1 text-micro tabular-nums {unread || selected ? 'text-fg-2' : 'text-subtle'}"
					>{time}</span
				>
			</span>
			<span class="flex min-w-0 items-center gap-2">
				<span class="min-w-0 flex-1 truncate text-sm leading-5 text-muted" data-testid="bot-row-preview">
					{#if bot.status === 'waiting'}
						<span class="font-medium text-waiting">Needs you</span>{#if bot.preview}<span
								aria-hidden="true">{' · '}</span><span class="blp" data-text={bot.preview}></span>{/if}
					{:else if bot.status === 'running' && !bot.preview}
						<span class="shimmer">Working…</span>
					{:else if bot.status === 'error'}
						<span class="font-medium text-danger">Failed</span>{#if bot.preview}<span
								aria-hidden="true">{' · '}</span><span class="blp" data-text={bot.preview}></span>{/if}
					{:else if bot.preview}
						{#if bot.status === 'running'}<span class="sr-only">Working: </span>{/if}<span class="blp" data-text={bot.preview}></span>
					{:else}
						<span class={selected ? 'text-muted' : 'text-subtle'}>{offline ? 'Offline' : 'No messages yet'}</span>
					{/if}
				</span>
				{#if unread === 1}
					<span class="inline-flex h-2 w-2 shrink-0 rounded-full bg-accent" data-testid="bot-row-unread"
						><span class="sr-only">1 unread</span></span
					>
				{:else if unread > 1}
					<span
						class="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-accent px-1 text-micro font-semibold tabular-nums text-on-accent"
						data-testid="bot-row-unread"
						><span aria-hidden="true">{unreadText(unread)}</span><span class="sr-only"
							>{unreadText(unread)} unread</span
						></span
					>
				{/if}
			</span>
		</span>
		{#if offline}<span class="sr-only">Offline</span>{/if}
	</svelte:element>
{/if}

<style>
	/* The preview is drawn from an attribute so the sidebar line is not a second DOM copy of
	   the chat's latest message (text search finds the message once). Screen readers still read it. */
	.blp::after {
		content: attr(data-text);
	}
</style>
