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

<!-- floats over the conversation (the page gives the scroller top padding); content scrolls under a soft blurred strip -->
<header
	class="relative z-10 flex min-w-0 shrink-0 items-center justify-between gap-2 px-3 md:gap-3 md:px-6 {cls}"
	style="height: calc(3.5rem + env(safe-area-inset-top)); padding-top: calc(0.25rem + env(safe-area-inset-top)); margin-bottom: calc(-3.5rem - env(safe-area-inset-top))"
	data-testid="channel-header"
	data-compact={compact ? 'true' : undefined}
>
	<div
		class="pointer-events-none absolute inset-x-0 top-0 -z-10 bg-gradient-to-b from-bg from-40% to-transparent"
		style="height: calc(5rem + env(safe-area-inset-top)); -webkit-mask-image: linear-gradient(#000 55%, transparent); mask-image: linear-gradient(#000 55%, transparent); backdrop-filter: blur(10px)"
		aria-hidden="true"
	></div>

	<div class="flex shrink-0 items-center gap-2">
		{#if back}{@render back()}{/if}
		{#if lead && !compact}
			<span
				class="hidden min-w-0 items-center gap-1.5 rounded-full border border-border bg-bg/80 py-1 pl-1 pr-2.5 text-meta text-muted shadow-sm backdrop-blur-md lg:inline-flex"
				data-testid="channel-lead"
			>
				<BotAvatar look={lead.look} size={16} />
				<span class="truncate">Answers by default: <span class="text-fg">{lead.name}</span></span>
			</span>
		{/if}
	</div>

	{#snippet title()}
		<BotAvatar look={first} stack={looks} size="sm" label={stackLabel} />
		<span class="flex min-w-0 items-baseline gap-1.5">
			<span class="truncate text-sm font-medium text-fg"><span class="text-subtle" aria-hidden="true">#</span><span data-testid="channel-name">{channel.name}</span></span>
			<span class="shrink-0 text-meta text-muted" data-testid="channel-count">
				{countText}{#if compact && lead}<span class="sr-only">, {lead.name} answers by default</span>{/if}
			</span>
		</span>
	{/snippet}

	<div class="flex min-w-0 items-center max-md:flex-1 max-md:justify-center md:absolute md:left-1/2 md:max-w-[40%] md:-translate-x-1/2">
		{#if ontitleclick}
			<button
				type="button"
				class="pressable flex min-w-0 items-center gap-2 rounded-full border border-border bg-bg/80 py-1.5 pl-2 pr-3.5 shadow-sm backdrop-blur-md hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring coarse:min-h-11 md:h-[42px] md:py-1"
				onclick={ontitleclick}
				aria-label="{channel.name}, {countText}. Show members"
			>
				{@render title()}
			</button>
		{:else}
			<div class="flex min-w-0 items-center gap-2 rounded-full border border-border bg-bg/80 py-1.5 pl-2 pr-3.5 shadow-sm backdrop-blur-md md:h-[42px] md:py-1">{@render title()}</div>
		{/if}
	</div>

	<!-- on phones under 380px these hide; the pill still opens the members panel -->
	<div class="flex shrink-0 items-center gap-1 max-[379px]:hidden">
		{@render actions?.()}
	</div>
</header>
