<script lang="ts">
	// Pinned bot tile for the top of the bot-first sidebar: big avatar, name, optional label chip.
	// Fixed width (w-tile) 4 fit in a 300px sidebar (the grid decides) with gaps. Selected = rounded raised plate.
	import type { BotSummary } from '$lib/bots/types';
	import BotAvatar from './BotAvatar.svelte';
	import { STATUS_TEXT, unreadText } from './BotListItem.svelte';

	interface Props {
		bot: BotSummary;
		selected?: boolean;
		href?: string;
		onclick?: (e: MouseEvent) => void;
		/** avatar size: 'lg' (64px) or a pixel number; default 48 */
		avatarSize?: 'lg' | number;
		class?: string;
	}
	let { bot, selected = false, href, onclick, avatarSize = 48, class: cls = '' }: Props = $props();

	const unread = $derived(Math.max(0, bot.unread ?? 0));
	const tag = $derived(href ? 'a' : onclick ? 'button' : 'div');
	const aria = $derived(
		[bot.name, bot.label, STATUS_TEXT[bot.status], unread ? `${unreadText(unread)} unread` : '']
			.filter(Boolean)
			.join(', ')
	);
</script>

<svelte:element
	this={tag}
	{href}
	type={tag === 'button' ? 'button' : undefined}
	{onclick}
	class="pressable flex w-full min-w-0 max-w-[84px] flex-col items-center gap-1 rounded-lg px-1 pb-2 pt-2.5 text-center {selected
		? 'bg-active'
		: 'hover:bg-hover'} {bot.status === 'offline' ? 'opacity-60' : ''} {cls}"
	aria-current={selected ? 'page' : undefined}
	aria-label={aria}
	role={tag === 'div' ? 'group' : undefined}
	title={bot.name}
	data-testid="bot-tile"
	data-status={bot.status}
	data-selected={selected || undefined}
>
	<BotAvatar look={bot.look} size={avatarSize} status={bot.status} unread={unread > 0} />
	<span class="mt-0.5 w-full truncate text-meta {unread ? 'font-semibold' : 'font-medium'} text-fg" aria-hidden="true"
		>{bot.name}</span
	>
	{#if bot.label}
		<span
			class="block h-4 max-w-full truncate rounded-full px-1.5 text-micro leading-4 text-muted {selected
				? 'bg-sidebar'
				: 'bg-raised'}"
			aria-hidden="true">{bot.label}</span
		>
	{/if}
</svelte:element>
