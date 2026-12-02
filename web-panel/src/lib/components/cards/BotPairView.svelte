<script lang="ts">
	// Read-only conversation between two bots ("A ⇄ B"): every message that went either way, in order,
	// with a coloured name label per bot, avatars and time stamps. Opened from a "Messaged X" line.
	import { channelsApi, type BotLinkRow } from '$lib/api/channels';
	import { errMessage } from '$lib/api/client';
	import { botDirectory } from '$lib/state/channels.svelte';
	import { colorVar } from '$lib/bots/look';
	import type { BotColor } from '$lib/bots/types';
	import { ms } from '$lib/util/time';
	import { stampsFor, stampLabel } from '$lib/util/timeLabel';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	interface Props {
		botId: string;
		otherId: string;
		/** the "Close" pill */
		onclose?: () => void;
		class?: string;
	}
	let { botId, otherId, onclose, class: cls = '' }: Props = $props();

	let links = $state<BotLinkRow[] | null>(null);
	let error = $state('');
	let token = 0;

	$effect(() => {
		if (!botDirectory.loaded) void botDirectory.load();
	});
	$effect(() => {
		const a = botId;
		const b = otherId;
		const mine = ++token;
		links = null;
		error = '';
		channelsApi
			.pair(a, b)
			.then((l) => {
				if (mine === token) links = l;
			})
			.catch((e) => {
				if (mine === token) error = errMessage(e);
			});
	});

	const a = $derived(botDirectory.chip(botId));
	const b = $derived(botDirectory.chip(otherId));
	const rows = $derived(links ?? []);
	const stamps = $derived(stampsFor(rows.map((l) => ms(l.created_at))));
	const side = (l: BotLinkRow) => (l.from_bot_id === botId ? 'a' : 'b');
	const sameRun = (i: number) => i > 0 && rows[i - 1]!.from_bot_id === rows[i]!.from_bot_id && !stamps.has(i);
	/** name colour as text: the avatar colour mixed toward the text colour so it keeps contrast */
	const textColor = (i: BotColor) => `color-mix(in srgb, ${colorVar(i)} 65%, var(--text))`;
	const who = (l: BotLinkRow) => (side(l) === 'a' ? a : b);
</script>

<section class="flex h-full min-h-0 w-full flex-col {cls}" data-testid="bot-pair-view" aria-label="{a.name} and {b.name}">
	<header class="flex shrink-0 items-center justify-between gap-3 px-4 py-3 sm:px-6">
		<h1 class="flex min-w-0 items-center gap-2 text-base font-semibold text-fg" data-testid="pair-title">
			<span class="shrink-0" aria-hidden="true"><BotAvatar look={a.look} size={22} /></span>
			<span class="truncate" style="color:{textColor(a.look.color)}">{a.name}</span>
			<span class="shrink-0 text-subtle" aria-hidden="true">⇄</span>
			<span class="sr-only">and</span>
			<span class="shrink-0" aria-hidden="true"><BotAvatar look={b.look} size={22} /></span>
			<span class="truncate" style="color:{textColor(b.look.color)}">{b.name}</span>
		</h1>
		{#if onclose}
			<button type="button" class="pressable shrink-0 rounded-full border border-border px-3 py-1 text-sm text-muted hover:bg-hover hover:text-fg coarse:min-h-11" data-testid="pair-close" onclick={onclose}>
				Close
			</button>
		{/if}
	</header>

	<div class="min-h-0 flex-1 overflow-y-auto px-4 pb-8 sm:px-6" data-testid="pair-scroll">
		<div class="mx-auto flex w-full max-w-[640px] flex-col gap-1">
			{#if error}
				<p class="py-6 text-center text-sm text-danger" role="alert" data-testid="pair-error">{error}</p>
			{:else if !links}
				<div class="flex justify-center py-10 text-subtle" role="status"><Spinner size={16} /><span class="sr-only">Loading</span></div>
			{:else if !rows.length}
				<p class="py-10 text-center text-sm text-subtle" data-testid="pair-empty">These two bots have not messaged each other yet.</p>
			{:else}
				<p class="py-1 text-center text-micro text-subtle">Read only. This is what the bots said to each other.</p>
				{#each rows as l, i (l.id)}
					{@const who_ = who(l)}
					{@const mineSide = side(l) === 'a'}
					{#if stamps.has(i)}
						<p class="meta py-2 text-center text-micro text-subtle" data-testid="pair-stamp">{stamps.get(i)}</p>
					{/if}
					<div
						class="flex items-end gap-2 {mineSide ? 'flex-row' : 'flex-row-reverse'} {sameRun(i) ? '' : 'mt-2'}"
						data-testid="pair-message"
						data-side={side(l)}
						data-kind={l.kind}
						data-status={l.status}
					>
						<span class="w-6 shrink-0 self-start pt-0.5" aria-hidden="true">
							{#if !sameRun(i)}<BotAvatar look={who_.look} size={24} />{/if}
						</span>
						<div class="flex min-w-0 max-w-[80%] flex-col {mineSide ? 'items-start' : 'items-end'}">
							{#if !sameRun(i)}
								<span class="mb-0.5 px-1 text-micro font-medium" style="color:{textColor(who_.look.color)}" data-testid="pair-name">{who_.name}</span>
							{/if}
							<p
								class="whitespace-pre-wrap break-words rounded-[18px] bg-bubble-bot px-3.5 py-2.5 text-sm leading-relaxed text-fg"
							>{l.text}</p>
							{#if ms(l.created_at)}<time class="px-1 pt-0.5 text-micro text-subtle" datetime={new Date(ms(l.created_at)).toISOString()} data-testid="pair-time">{stampLabel(ms(l.created_at))}</time>{/if}
							{#if l.status === 'blocked'}
								<span class="px-1 pt-0.5 text-micro text-waiting">Stopped before it was delivered</span>
							{/if}
						</div>
					</div>
				{/each}
			{/if}
		</div>
	</div>
</section>
