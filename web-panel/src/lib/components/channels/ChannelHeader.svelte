<script lang="ts">
	// Chat header for a channel (a group chat of bots). Wide: stacked avatars, name, member count,
	// the "lead" chip and an actions slot. Compact (phones): back slot, smaller stack, name + count only.
	import type { Snippet } from 'svelte';
	import type { ChannelSummary } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';

	interface Props {
		channel: ChannelSummary;
		/** id of the bot that answers when nobody is named */
		leadId?: string | null;
		/** phone layout: back button slot, no lead chip */
		compact?: boolean;
		/** e.g. a back button (compact) */
		back?: Snippet;
		/** right-side buttons: members toggle, settings */
		actions?: Snippet;
		/** clicking the name/avatars, e.g. to open the members panel */
		ontitleclick?: () => void;
		class?: string;
	}
	let { channel, leadId = null, compact = false, back, actions, ontitleclick, class: cls = '' }: Props = $props();

	const lead = $derived(leadId ? channel.members.find((m) => m.id === leadId) : undefined);
	const count = $derived(channel.members.length);
	const countText = $derived(`${count} ${count === 1 ? 'bot' : 'bots'}`);
	const looks = $derived(channel.members.map((m) => m.look)); // BotAvatar shows 3, or 2 and +N
	const first = $derived(channel.members[0]?.look ?? { shape: 'orb' as const, color: 10 as const });
	const stackLabel = $derived(
		`${channel.name}: ${channel.members.map((m) => m.name).join(', ') || 'no bots yet'}`
	);
</script>

<header
	class="flex min-w-0 items-center gap-2 border-b border-border bg-bg {compact ? 'h-14 px-2' : 'h-16 px-4'} {cls}"
	data-testid="channel-header"
	data-compact={compact ? 'true' : undefined}
>
	{#if back}<div class="shrink-0">{@render back()}</div>{/if}

	{#snippet title()}
		<BotAvatar look={first} stack={looks} size={compact ? 'sm' : 'md'} label={stackLabel} />
		<span class="flex min-w-0 flex-col text-left">
			<span class="truncate text-label text-fg" data-testid="channel-name">{channel.name}</span>
			<span class="truncate text-meta text-muted" data-testid="channel-count">
				{countText}{#if compact && lead}<span class="sr-only">, {lead.name} answers by default</span>{/if}
			</span>
		</span>
	{/snippet}

	{#if ontitleclick}
		<button
			type="button"
			class="pressable -ml-1 flex min-w-0 items-center gap-2.5 rounded-card px-1.5 py-1 coarse:min-h-11 hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
			onclick={ontitleclick}
			aria-label="{channel.name}, {countText}. Show members"
		>
			{@render title()}
		</button>
	{:else}
		<div class="flex min-w-0 items-center gap-2.5 px-0.5">{@render title()}</div>
	{/if}

	{#if lead && !compact}
		<span
			class="ml-1 hidden min-w-0 items-center gap-1.5 rounded-full bg-raised py-1 pl-1 pr-2.5 text-meta text-muted md:inline-flex"
			data-testid="channel-lead"
		>
			<BotAvatar look={lead.look} size={16} />
			<span class="truncate">Answers by default: <span class="text-fg">{lead.name}</span></span>
		</span>
	{/if}

	<div class="ml-auto flex shrink-0 items-center gap-1">
		{@render actions?.()}
	</div>
</header>
