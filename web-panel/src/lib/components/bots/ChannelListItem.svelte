<script lang="ts">
	// One channel row in the bot-first sidebar: stacked member avatars, "#name", member count,
	// time, one-line preview and an unread count. Same rhythm as BotListItem.
	import type { ChannelSummary } from '$lib/bots/types';
	import BotAvatar from './BotAvatar.svelte';
	import Icon from '../Icon.svelte';
	import { rowTime, unreadText } from './BotListItem.svelte';

	interface Props {
		channel: ChannelSummary;
		selected?: boolean;
		href?: string;
		onclick?: (e: MouseEvent) => void;
		/** rail mode: stacked avatars only, name in the tooltip and aria-label */
		compact?: boolean;
		now?: Date;
		class?: string;
	}
	let { channel, selected = false, href, onclick, compact = false, now, class: cls = '' }: Props = $props();

	const unread = $derived(Math.max(0, channel.unread ?? 0));
	const time = $derived(rowTime(channel.lastAt, now ?? new Date()));
	const tag = $derived(href ? 'a' : onclick ? 'button' : 'div');
	const count = $derived(channel.members.length);
	const looks = $derived(channel.members.map((m) => m.look));
	const lead = $derived(channel.members[0]?.look ?? { shape: 'orb' as const, color: 10 as const });
	const working = $derived(channel.members.some((m) => m.status === 'running'));
	const memberText = $derived(`${count} ${count === 1 ? 'member' : 'members'}`);
	const aria = $derived(
		[`#${channel.name}`, memberText, unread ? `${unreadText(unread)} unread` : ''].filter(Boolean).join(', ')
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
		role={tag === 'div' ? 'group' : undefined}
		data-testid="channel-row"
		data-compact="true"
	>
		<BotAvatar look={lead} stack={looks} size="md" unread={unread > 0} />
		<span
			class="pointer-events-none absolute left-full top-1/2 z-popover ml-2 -translate-y-1/2 whitespace-nowrap rounded-ctl bg-inverse px-2 py-1 text-meta text-on-inverse opacity-0 transition-opacity duration-fast group-hover:opacity-100 group-focus-visible:opacity-100"
			aria-hidden="true">#{channel.name}</span
		>
	</svelte:element>
{:else}
	<!-- svelte-ignore a11y_no_static_element_interactions -- rendered as <a> or <button> -->
	<svelte:element
		this={tag}
		{href}
		type={tag === 'button' ? 'button' : undefined}
		{onclick}
		class="pressable flex w-full min-w-0 items-center gap-3 rounded-card px-2 py-2 text-left {selected
			? 'bg-active'
			: 'hover:bg-hover'} {cls}"
		aria-current={selected ? 'page' : undefined}
		data-testid="channel-row"
		data-selected={selected || undefined}
	>
		<BotAvatar look={lead} stack={looks} size="md" unread={unread > 0} class="shrink-0" />
		<span class="flex min-w-0 flex-1 flex-col">
			<span class="flex min-w-0 items-center gap-1.5">
				<span class="truncate text-sm {unread ? 'font-semibold' : 'font-medium'} text-fg" data-testid="channel-row-name"
					><span class={selected ? 'text-muted' : 'text-subtle'} aria-hidden="true">#</span><span class="sr-only">Channel </span>{channel.name}</span
				>
				<span class="inline-flex shrink-0 items-center gap-0.5 text-micro {selected ? 'text-muted' : 'text-subtle'}" title={memberText}
					><Icon name="users" size={12} /><span aria-hidden="true">{count}</span><span class="sr-only"
						>{memberText}</span
					></span
				>
				<span class="ml-auto shrink-0 pl-1 text-micro tabular-nums {unread || selected ? 'text-fg-2' : 'text-subtle'}"
					>{time}</span
				>
			</span>
			<span class="flex min-w-0 items-center gap-2">
				<span class="min-w-0 flex-1 truncate text-sm leading-5 text-muted" data-testid="channel-row-preview">
					{#if channel.preview}
						{channel.preview}
					{:else if working}
						<span class="shimmer">Working…</span>
					{:else}
						<span class={selected ? 'text-muted' : 'text-subtle'}>No messages yet</span>
					{/if}
				</span>
				{#if unread > 0}
					<span
						class="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-accent px-1 text-micro font-semibold tabular-nums text-on-accent"
						data-testid="channel-row-unread"
						><span aria-hidden="true">{unreadText(unread)}</span><span class="sr-only"
							>{unreadText(unread)} unread</span
						></span
					>
				{/if}
			</span>
		</span>
	</svelte:element>
{/if}
