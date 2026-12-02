<script lang="ts">
	// Members list for a channel's right panel: one row per bot (avatar, name, label, Lead chip, overflow
	// menu with Make lead / Remove) and "+ Add member", a searchable picker over the bench of other bots.
	// A channel holds at most `cap` bots; at the cap the add button is disabled and says why.
	import type { BotSummary } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Menu from '$lib/components/Menu.svelte';

	interface Props {
		members: BotSummary[];
		/** every bot the user has; ones already in the channel are left out of the picker */
		bench: BotSummary[];
		leadId?: string | null;
		cap?: number;
		/** the add picker, bindable so a parent (or the kit) can open it */
		pickerOpen?: boolean;
		onadd?: (bot: BotSummary) => void;
		onremove?: (bot: BotSummary) => void;
		onsetlead?: (bot: BotSummary) => void;
		/** shows a "Rename channel" button at the top (for phones where the header hides it) */
		onrename?: () => void;
		class?: string;
	}
	let {
		members,
		bench,
		leadId = null,
		cap = 6,
		pickerOpen = $bindable(false),
		onadd,
		onremove,
		onsetlead,
		onrename,
		class: cls = ''
	}: Props = $props();

	const uid = `cm${Math.random().toString(36).slice(2, 9)}`;
	let query = $state('');

	const atCap = $derived(members.length >= cap);
	const memberIds = $derived(new Set(members.map((m) => m.id)));
	const candidates = $derived(bench.filter((b) => !memberIds.has(b.id)));
	const matches = $derived.by(() => {
		const q = query.trim().toLowerCase();
		if (!q) return candidates;
		return candidates.filter((b) => [b.name, b.label ?? ''].some((s) => s.toLowerCase().includes(q)));
	});
	// lead first, then the order given
	const rows = $derived([...members].sort((a, b) => Number(b.id === leadId) - Number(a.id === leadId)));

	$effect(() => {
		if (!pickerOpen) query = '';
	});
	$effect(() => {
		if (atCap) pickerOpen = false;
	});

	const item =
		'pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover focus-visible:bg-hover focus-visible:outline-none';
</script>

<section class="flex flex-col gap-2 {cls}" data-testid="channel-members" aria-labelledby="{uid}-h">
	{#if onrename}
		<div class="px-1">
			<button
				type="button"
				class="pressable inline-flex h-10 coarse:h-11 items-center gap-3.5 rounded-full px-2.5 text-base text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
				data-testid="channel-rename-sheet"
				onclick={onrename}
			>
				<Icon name="compose" size={15} />
				Rename channel
			</button>
		</div>
	{/if}
	<div class="flex items-baseline justify-between px-1">
		<h3 id="{uid}-h" class="text-label text-muted">Members</h3>
		<span class="meta tabular-nums" data-testid="channel-members-count">{members.length} of {cap}</span>
	</div>

	{#if members.length}
		<ul class="flex flex-col" aria-label="Bots in this channel">
			{#each rows as m (m.id)}
				{@const isLead = m.id === leadId}
				<li
					class="group flex items-center gap-3 rounded-card px-1.5 py-1.5 coarse:min-h-11 hover:bg-hover"
					data-testid="channel-member"
					data-bot-id={m.id}
					data-lead={isLead ? 'true' : undefined}
				>
					<BotAvatar look={m.look} size="md" status={m.status} />
					<span class="flex min-w-0 flex-1 flex-col">
						<span class="flex min-w-0 items-center gap-1.5">
							<span class="truncate text-base text-fg">{m.name}</span>
							{#if isLead}<Badge tone="accent">Lead</Badge>{/if}
						</span>
						{#if m.label}<span class="truncate text-meta text-subtle">{m.label}</span>{/if}
					</span>
					<Menu align="end" width="w-56">
						{#snippet trigger({ toggle, open, controls })}
							<button
								type="button"
								class="pressable inline-grid h-8 w-8 coarse:h-11 coarse:w-11 place-items-center rounded-full text-muted hover:bg-active hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
								aria-haspopup="menu"
								aria-expanded={open}
								aria-controls={open ? controls : undefined}
								aria-label="Options for {m.name}"
								data-testid="channel-member-more"
								onclick={toggle}><Icon name="more" size={15} /></button
							>
						{/snippet}
						{#snippet children({ close })}
						{#if !isLead}
							<button
								type="button"
								role="menuitem"
								class={item}
								data-action="make-lead"
								onclick={() => {
									close();
									onsetlead?.(m);
								}}
							>
								<Icon name="chat" size={14} />
								<span class="min-w-0 flex-1">
									<span class="block">Make lead</span>
									<span class="block text-xs text-subtle">Answers when you don't name a bot</span>
								</span>
							</button>
						{/if}
						<button
							type="button"
							role="menuitem"
							class="{item} text-danger"
							data-action="remove"
							onclick={() => {
								close();
								onremove?.(m);
							}}
						>
							<Icon name="x" size={14} />
							<span>Remove from channel</span>
						</button>
						{/snippet}
					</Menu>
				</li>
			{/each}
		</ul>
	{:else}
		<p class="px-1 text-sm text-muted">No bots yet. Add one to start the conversation.</p>
	{/if}

	<div class="flex flex-col gap-1.5 px-1">
		<Menu bind:open={pickerOpen} width="w-72">
			{#snippet trigger({ toggle, open, controls })}
				<button
					type="button"
					class="pressable inline-flex h-10 coarse:h-11 items-center gap-3.5 rounded-full px-2.5 text-base text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent"
					aria-haspopup="menu"
					aria-expanded={open}
					aria-controls={open ? controls : undefined}
					aria-describedby="{uid}-cap"
					disabled={atCap}
					data-testid="channel-add-member"
					onclick={toggle}
				>
					<Icon name="plus" size={15} />
					Add Member
				</button>
			{/snippet}
			{#snippet header()}
				<label class="sr-only" for="{uid}-q">Search bots</label>
				<div class="flex items-center gap-2 rounded-ctl px-2">
					<Icon name="search" size={14} class="text-subtle" />
					<input
						id="{uid}-q"
						data-menu-search
						bind:value={query}
						placeholder="Search your bots"
						autocomplete="off"
						class="h-8 coarse:h-11 w-full bg-transparent text-[16px] text-fg placeholder:text-subtle focus:outline-none md:text-sm"
						data-testid="channel-add-search"
					/>
				</div>
			{/snippet}
			{#snippet children({ close })}
				{#if matches.length}
					{#each matches as b (b.id)}
						<button
							type="button"
							role="menuitem"
							class={item}
							data-testid="channel-add-option"
							data-bot-id={b.id}
							onclick={() => {
								close();
								onadd?.(b);
							}}
						>
							<BotAvatar look={b.look} size="sm" />
							<span class="flex min-w-0 flex-1 flex-col">
								<span class="truncate">{b.name}</span>
								{#if b.label}<span class="truncate text-xs text-subtle">{b.label}</span>{/if}
							</span>
						</button>
					{/each}
				{:else}
					<p class="px-2.5 py-3 text-sm text-muted" role="status">
						{candidates.length ? 'No bots match.' : 'All your bots are already here.'}
					</p>
				{/if}
			{/snippet}
		</Menu>
		<!-- only shown when it matters; the "N of 6" count above says the rest -->
		<p id="{uid}-cap" class={atCap ? 'text-meta text-waiting' : 'sr-only'} data-testid="channel-cap-note">
			{atCap ? `This channel is full: up to ${cap} bots. Remove one to add another.` : `Up to ${cap} bots per channel.`}
		</p>
	</div>
</section>
