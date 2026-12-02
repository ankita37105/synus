<script module lang="ts">
	import type { SystemLineKind } from '$lib/bots/types';
	import type { IconName } from '$lib/components/Icon.svelte';

	export const SYSTEM_ICON: Record<SystemLineKind, IconName> = {
		messaged: 'arrow-up',
		message_from: 'chat',
		exchange: 'users',
		routine_created: 'clock',
		routine_ran: 'clock',
		joined: 'plus',
		rollover: 'layers',
		note: 'activity',
		guard: 'shield',
		left: 'x',
		lead: 'user',
		picked: 'user'
	};
</script>

<script lang="ts">
	// A quiet centred line in a chat timeline: what happened between bots, routines and the
	// chat itself ("Messaged ● Rankem Engineer", "Created routine ⏱ Overnight PRs"). With
	// `expandable` the line is a button that reveals `children` (e.g. the exchanged messages).
	import type { Snippet } from 'svelte';
	import type { BotLook } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';

	type Bot = { name: string; look: BotLook };
	interface Props {
		kind: SystemLineKind;
		bots?: Bot[];
		/** routine name, outcome ("quiet") or the note itself */
		text?: string;
		/** exchange only: how many messages went back and forth */
		count?: number;
		/** ISO time: tooltip on desktop, visible on mobile */
		at?: string;
		/** the line toggles `children` */
		expandable?: boolean;
		/** start expanded */
		open?: boolean;
		children?: Snippet;
		class?: string;
	}
	let {
		kind,
		bots = [],
		text,
		count,
		at,
		expandable = false,
		open = $bindable(false),
		children,
		class: cls = ''
	}: Props = $props();

	const uid = $props.id();
	const canOpen = $derived(expandable && !!children);

	const when = $derived.by(() => {
		if (!at) return null;
		const d = new Date(at);
		if (Number.isNaN(d.getTime())) return null;
		return {
			short: d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }),
			full: d.toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
		};
	});

	const plural = (n: number, w: string) => `${n} ${w}${n === 1 ? '' : 's'}`;
	const names = $derived(bots.map((b) => b.name).join(', '));
	const exchangeCount = $derived(count ?? 0);
</script>

{#snippet chip(b: Bot)}
	<span class="inline-flex min-w-0 items-center gap-1 align-middle">
		<span class="shrink-0" aria-hidden="true"><BotAvatar look={b.look} size={14} /></span>
		<span class="truncate font-medium text-muted">{b.name}</span>
	</span>
{/snippet}

{#snippet stackChip()}
	<span class="inline-flex min-w-0 items-center gap-1 align-middle">
		{#if bots.length}
			<span class="shrink-0" aria-hidden="true">
				<BotAvatar look={bots[0].look} size={18} stack={bots.map((b) => b.look)} />
			</span>
		{/if}
		{#if bots.length === 1}
			<span class="truncate font-medium text-muted">{bots[0].name}</span>
		{:else}
			<span class="font-medium text-muted" title={names}>{plural(bots.length, 'bot')}</span>
			<span class="sr-only">: {names}</span>
		{/if}
	</span>
{/snippet}

{#snippet body()}
	<Icon name={SYSTEM_ICON[kind] ?? 'activity'} size={12} class="shrink-0 opacity-80" />
	<span class="inline-flex min-w-0 flex-wrap items-center justify-center gap-x-1 gap-y-0.5">
		{#if kind === 'messaged'}
			<span>Messaged</span>
			{#each bots as b (b.name)}{@render chip(b)}{/each}
		{:else if kind === 'message_from'}
			<span>Message from</span>
			{#each bots as b (b.name)}{@render chip(b)}{/each}
		{:else if kind === 'exchange'}
			<span>{exchangeCount ? plural(exchangeCount, 'message') : 'Messages'} with</span>
			{@render stackChip()}
		{:else if kind === 'routine_created'}
			<span>Created routine</span>
			{#if text}<span class="truncate font-medium text-muted">{text}</span>{/if}
		{:else if kind === 'routine_ran'}
			<span>From routine</span>
			{#if text}<span aria-hidden="true">·</span><span>{text}</span>{/if}
		{:else if kind === 'joined'}
			<span>Added</span>
			{#each bots as b, i (b.name)}{#if i > 0}<span>,</span>{/if}{@render chip(b)}{/each}
			<span>to the channel</span>
		{:else if kind === 'left'}
			<span>Removed</span>
			{#each bots as b, i (b.name)}{#if i > 0}<span>,</span>{/if}{@render chip(b)}{/each}
			<span>from the channel</span>
		{:else if kind === 'lead'}
			{#each bots as b (b.name)}{@render chip(b)}{/each}
			<span>now leads the channel</span>
		{:else if kind === 'guard'}
			<span class="text-waiting">{text ?? 'Stopped: these bots messaged each other too often'}</span>
		{:else if kind === 'rollover'}
			<span>{text ?? 'Fresh context — earlier chat summarised'}</span>
		{:else}
			<span>{text ?? ''}</span>
		{/if}
	</span>
	{#if when}
		<time
			datetime={at}
			class="meta shrink-0 text-micro sm:opacity-0 sm:transition-opacity sm:group-hover:opacity-100 sm:group-focus-within:opacity-100"
			>· {when.short}</time
		>
	{/if}
	{#if canOpen}
		<Icon
			name="chevron-down"
			size={12}
			class="shrink-0 transition-transform duration-fast {open ? 'rotate-180' : ''}"
		/>
	{/if}
{/snippet}

<div
	class="group flex w-full min-w-0 flex-col items-center px-4 py-1 {cls}"
	data-testid="system-line"
	data-kind={kind}
>
	{#if canOpen}
		<button
			type="button"
			class="pressable inline-flex max-w-full items-center justify-center gap-1.5 rounded-full px-2.5 py-0.5 text-center text-micro text-subtle hover:bg-hover hover:text-muted"
			aria-expanded={open}
			aria-controls="{uid}-more"
			title={when?.full}
			data-testid="system-line-toggle"
			onclick={() => (open = !open)}
		>
			{@render body()}
		</button>
	{:else}
		<div
			class="inline-flex max-w-full items-center justify-center gap-1.5 px-2.5 py-0.5 text-center text-micro text-subtle"
			title={when?.full}
		>
			{@render body()}
		</div>
	{/if}
	{#if canOpen && open}
		<div
			id="{uid}-more"
			class="rise mt-1.5 w-full max-w-[560px] rounded-card border border-border bg-transparent px-3 py-2.5 text-left text-sm"
			data-testid="system-line-more"
		>
			{@render children?.()}
		</div>
	{/if}
</div>
