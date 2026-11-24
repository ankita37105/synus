<script lang="ts">
	// Kit: bot-first sidebar pieces (BotListItem, ChannelListItem, BotTile, FolderHeader) and a
	// static 300px composition plus the collapsed rail. Sample data only.
	import type { BotSummary, ChannelSummary } from '$lib/bots/types';
	import BotListItem from '$lib/components/bots/BotListItem.svelte';
	import ChannelListItem from '$lib/components/bots/ChannelListItem.svelte';
	import BotTile from '$lib/components/bots/BotTile.svelte';
	import FolderHeader from '$lib/components/bots/FolderHeader.svelte';
	import Menu from '$lib/components/Menu.svelte';
	import Icon from '$lib/components/Icon.svelte';

	const now = new Date();
	const ago = (min: number) => new Date(now.getTime() - min * 60_000).toISOString();

	const bots: Record<string, BotSummary> = {
		gus: { id: 'gus', name: 'Gus', label: 'Infra', look: { shape: 'orb', color: 1 }, status: 'running', lastAt: ago(2) },
		iris: {
			id: 'iris',
			name: 'Iris',
			label: 'Data',
			look: { shape: 'petal', color: 7 },
			status: 'waiting',
			preview: 'Approve the write to the billing table?',
			lastAt: ago(14),
			unread: 2
		},
		quill: {
			id: 'quill',
			name: 'Quill',
			label: 'Docs',
			look: { shape: 'square', color: 4 },
			status: 'idle',
			preview: 'Release notes for 3.5 are drafted, want a look?',
			lastAt: ago(60 * 26),
			unread: 14
		},
		rankem: {
			id: 'rankem',
			name: 'Rankem Engineer',
			label: 'Bug fixer',
			look: { shape: 'hex', color: 9 },
			status: 'running',
			preview: 'Opened PR #412: fix flaky login retry',
			lastAt: ago(40)
		},
		jenny: {
			id: 'jenny',
			name: 'Jenny',
			look: { shape: 'blob', color: 6 },
			status: 'idle',
			preview: 'Morning digest sent to #ops.',
			lastAt: ago(60 * 24 * 3)
		},
		nightly: {
			id: 'nightly',
			name: 'Nightly backups with a very long bot name',
			label: 'Engineering and platform',
			look: { shape: 'diamond', color: 3 },
			status: 'error',
			preview: 'Backup to s3 failed: access denied',
			lastAt: ago(60 * 24 * 12),
			unread: 1
		},
		scout: {
			id: 'scout',
			name: 'Scout',
			label: 'Research',
			look: { shape: 'ring', color: 5 },
			status: 'offline',
			preview: 'Server first-vps is offline.',
			lastAt: ago(60 * 24 * 40)
		},
		fresh: { id: 'fresh', name: 'New bot', look: { shape: 'spark', color: 8 }, status: 'idle' }
	};
	const b = bots;

	const channel: ChannelSummary = {
		id: 'ops',
		name: 'ops',
		members: [b.gus, b.iris, b.jenny, b.quill],
		preview: 'Gus: disk on first-vps is at 91%',
		lastAt: ago(5),
		unread: 3
	};
	const quietChannel: ChannelSummary = {
		id: 'launch',
		name: 'launch-week',
		members: [b.rankem, b.quill],
		lastAt: ago(60 * 30)
	};

	const pinned = [b.gus, b.iris, b.quill];
	let selectedId = $state('iris');
	let folders = $state<Record<string, boolean>>({ ops: false, eng: false, unassigned: false, hidden: true });
	const toggle = (k: string) => (folders[k] = !folders[k]);
	let plusOpen = $state(false);
	let search = $state('');
	let demoCollapsed = $state(false);
	let lastAction = $state('');

	const states: { title: string; bot: BotSummary; selected?: boolean }[] = [
		{ title: 'Default', bot: b.jenny },
		{ title: 'Selected', bot: b.quill, selected: true },
		{ title: 'Running, no preview', bot: b.gus },
		{ title: 'Running, with preview', bot: b.rankem },
		{ title: 'Waiting (needs you) + unread', bot: b.iris },
		{ title: 'Unread 9+', bot: b.quill },
		{ title: 'Error, long name + label', bot: b.nightly },
		{ title: 'Offline', bot: b.scout },
		{ title: 'Empty (no messages)', bot: b.fresh }
	];
</script>

{#snippet sidebar(rail: boolean)}
	{#if rail}
		<nav
			class="flex w-rail flex-col items-center gap-1 rounded-island border border-border bg-sidebar py-3"
			aria-label="Bots (collapsed)"
			data-testid="kit-rail"
		>
			<button
				type="button"
				class="pressable grid h-11 w-11 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="New bot or channel"><Icon name="plus" size={18} /></button
			>
			<div class="my-1 h-px w-6 bg-border" aria-hidden="true"></div>
			{#each [b.gus, b.iris, b.quill, b.rankem, b.scout] as bot (bot.id)}
				<BotListItem {bot} compact selected={selectedId === bot.id} onclick={() => (selectedId = bot.id)} />
			{/each}
			<ChannelListItem channel={channel} compact onclick={() => (lastAction = 'open #ops')} />
			<div class="flex-1"></div>
			<button
				type="button"
				class="pressable grid h-11 w-11 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label="Help">?</button
			>
		</nav>
	{:else}
		<nav
			class="flex w-sidebar2 flex-col rounded-island border border-border bg-sidebar"
			aria-label="Bots"
			data-testid="kit-sidebar"
		>
			<div class="flex items-center gap-1 px-3 pb-2 pt-3">
				<span class="flex-1 pl-1 text-label">Synus</span>
				<Menu bind:open={plusOpen} align="end" width="w-48">
					{#snippet trigger({ toggle, controls })}
						<button
							type="button"
							class="pressable grid h-9 w-9 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
							aria-label="New"
							aria-haspopup="menu"
							aria-expanded={plusOpen}
							aria-controls={plusOpen ? controls : undefined}
							onclick={toggle}><Icon name="plus" size={18} /></button
						>
					{/snippet}
					{#snippet children({ close })}
						<button
							type="button"
							role="menuitem"
							class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover"
							onclick={() => {
								lastAction = 'New bot';
								close();
							}}><Icon name="bot" size={16} />New bot</button
						>
						<button
							type="button"
							role="menuitem"
							class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover"
							onclick={() => {
								lastAction = 'New channel';
								close();
							}}><Icon name="users" size={16} />New channel</button
						>
					{/snippet}
				</Menu>
				<button
					type="button"
					class="pressable grid h-9 w-9 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
					aria-label="Collapse sidebar"><Icon name="menu" size={18} /></button
				>
			</div>
			<label class="mx-3 mb-3 flex h-9 items-center gap-2 rounded-full bg-surface px-3 text-muted focus-within:ring-2 focus-within:ring-ring">
				<Icon name="search" size={15} />
				<span class="sr-only">Search bots</span>
				<input
					bind:value={search}
					type="search"
					placeholder="Search"
					class="min-w-0 flex-1 bg-transparent text-sm text-fg placeholder:text-subtle focus:outline-none"
				/>
			</label>
			<div class="flex justify-between gap-1 px-3 pb-2" role="list" aria-label="Pinned bots">
				{#each pinned as bot (bot.id)}
					<div role="listitem">
						<BotTile {bot} selected={selectedId === bot.id} onclick={() => (selectedId = bot.id)} />
					</div>
				{/each}
			</div>
			<div class="flex flex-col gap-0.5 px-2 pb-2">
				<FolderHeader name="Ops" count={3} collapsed={folders.ops} ontoggle={() => toggle('ops')} onadd={() => (lastAction = 'add to Ops')} controls="kit-f-ops" />
				{#if !folders.ops}
					<div id="kit-f-ops" class="flex flex-col gap-0.5">
						<ChannelListItem {channel} {now} onclick={() => (lastAction = 'open #ops')} />
						{#each [b.gus, b.iris] as bot (bot.id)}
							<BotListItem {bot} {now} selected={selectedId === bot.id} onclick={() => (selectedId = bot.id)} />
						{/each}
					</div>
				{/if}
				<FolderHeader name="Engineering" count={3} collapsed={folders.eng} ontoggle={() => toggle('eng')} onadd={() => (lastAction = 'add to Engineering')} controls="kit-f-eng" />
				{#if !folders.eng}
					<div id="kit-f-eng" class="flex flex-col gap-0.5">
						{#each [b.rankem, b.quill, b.nightly] as bot (bot.id)}
							<BotListItem {bot} {now} selected={selectedId === bot.id} onclick={() => (selectedId = bot.id)} />
						{/each}
					</div>
				{/if}
				<FolderHeader name="Unassigned" count={2} collapsed={folders.unassigned} ontoggle={() => toggle('unassigned')} controls="kit-f-un" />
				{#if !folders.unassigned}
					<div id="kit-f-un" class="flex flex-col gap-0.5">
						{#each [b.jenny, b.scout] as bot (bot.id)}
							<BotListItem {bot} {now} selected={selectedId === bot.id} onclick={() => (selectedId = bot.id)} />
						{/each}
					</div>
				{/if}
				<FolderHeader name="Hidden bots" count={4} collapsed={folders.hidden} ontoggle={() => toggle('hidden')} controls="kit-f-hidden" />
				{#if !folders.hidden}
					<p id="kit-f-hidden" class="px-3 py-2 text-meta text-subtle">4 hidden bots would list here.</p>
				{/if}
			</div>
			<div class="mt-auto flex flex-col gap-0.5 border-t border-border p-2">
				<button type="button" class="pressable flex min-h-10 items-center gap-3 rounded-card px-2 text-sm text-fg-2 hover:bg-hover">
					<span class="grid h-6 w-6 place-items-center text-muted"><Icon name="plug" size={16} /></span>Connectors
				</button>
				<button type="button" class="pressable flex min-h-11 items-center gap-3 rounded-card px-2 text-sm hover:bg-hover">
					<span class="grid h-7 w-7 place-items-center rounded-full bg-raised text-meta font-medium text-fg">S</span>
					<span class="flex-1 truncate text-left font-medium">Sam Rivera</span>
					<Icon name="more" size={16} class="text-subtle" />
				</button>
			</div>
		</nav>
	{/if}
{/snippet}

<div class="flex flex-col gap-10">
	<div>
		<h3 class="mb-1 text-label">Composition</h3>
		<p class="mb-4 text-meta text-subtle">
			300px sidebar (w-sidebar2) and the collapsed rail (w-rail). Click rows, tiles, folder headers and the "+".
			{#if lastAction}<span class="text-fg-2" aria-live="polite">Last: {lastAction}</span>{/if}
		</p>
		<div class="flex flex-wrap items-start gap-6">
			{@render sidebar(false)}
			{@render sidebar(true)}
		</div>
	</div>

	<div>
		<h3 class="mb-4 text-label">BotListItem states</h3>
		<div class="flex flex-wrap items-start gap-6">
			<div class="flex-1 min-w-[420px] rounded-card border border-border bg-sidebar p-3">
				<p class="mb-2 text-meta text-subtle">Wide</p>
				<div class="flex flex-col gap-2">
					{#each states as s (s.title)}
						<div>
							<p class="mb-0.5 px-2 text-micro text-subtle">{s.title}</p>
							<BotListItem bot={s.bot} {now} selected={s.selected} href="#bot-{s.bot.id}" />
						</div>
					{/each}
				</div>
			</div>
			<div class="w-[375px] rounded-card border border-border bg-sidebar p-3">
				<p class="mb-2 text-meta text-subtle">375px</p>
				<div class="flex flex-col gap-0.5">
					{#each states as s (s.title)}
						<BotListItem bot={s.bot} {now} selected={s.selected} onclick={() => (lastAction = s.bot.name)} />
					{/each}
				</div>
			</div>
		</div>
		<p class="mb-2 mt-4 text-meta text-subtle">Compact (rail): hover or focus for the name</p>
		<div class="flex gap-2 rounded-card border border-border bg-sidebar p-3">
			{#each states as s (s.title)}
				<BotListItem bot={s.bot} compact selected={s.selected} onclick={() => {}} />
			{/each}
		</div>
	</div>

	<div>
		<h3 class="mb-4 text-label">ChannelListItem</h3>
		<div class="flex flex-wrap items-start gap-6">
			<div class="flex-1 min-w-[420px] rounded-card border border-border bg-sidebar p-3">
				<ChannelListItem {channel} {now} href="#ch-ops" />
				<ChannelListItem channel={quietChannel} {now} selected href="#ch-launch" />
			</div>
			<div class="w-[375px] rounded-card border border-border bg-sidebar p-3">
				<ChannelListItem {channel} {now} onclick={() => {}} />
				<ChannelListItem channel={quietChannel} {now} onclick={() => {}} />
				<div class="mt-2 flex gap-2"><ChannelListItem {channel} compact onclick={() => {}} /></div>
			</div>
		</div>
	</div>

	<div>
		<h3 class="mb-4 text-label">BotTile</h3>
		<div class="flex flex-wrap items-start gap-6">
			<div class="flex flex-1 min-w-[420px] flex-wrap gap-2 rounded-card border border-border bg-sidebar p-3">
				<BotTile bot={b.gus} onclick={() => {}} />
				<BotTile bot={b.iris} selected onclick={() => {}} />
				<BotTile bot={b.quill} onclick={() => {}} />
				<BotTile bot={b.nightly} onclick={() => {}} />
				<BotTile bot={b.scout} onclick={() => {}} />
				<BotTile bot={b.jenny} avatarSize="lg" onclick={() => {}} />
			</div>
			<div class="w-[375px] rounded-card border border-border bg-sidebar p-3">
				<div class="grid grid-cols-4 gap-1 justify-items-center">
					{#each [b.gus, b.iris, b.quill, b.rankem] as bot (bot.id)}
						<BotTile {bot} selected={bot.id === 'quill'} href="#tile-{bot.id}" />
					{/each}
				</div>
			</div>
		</div>
	</div>

	<div>
		<h3 class="mb-4 text-label">FolderHeader</h3>
		<div class="flex flex-wrap items-start gap-6">
			<div class="flex-1 min-w-[420px] rounded-card border border-border bg-sidebar p-3">
				<FolderHeader name="Engineering" count={12} collapsed={demoCollapsed} ontoggle={() => (demoCollapsed = !demoCollapsed)} onadd={() => (lastAction = 'add')} />
				<FolderHeader name="Hidden bots" count={4} collapsed ontoggle={() => {}} />
				<FolderHeader name="No count, with add" collapsed={false} ontoggle={() => {}} onadd={() => {}} addLabel="New bot in folder" />
			</div>
			<div class="w-[375px] rounded-card border border-border bg-sidebar p-3">
				<FolderHeader name="A folder name that is far too long to fit on one line" count={128} collapsed={false} ontoggle={() => {}} onadd={() => {}} />
				<FolderHeader name="Unassigned" count={0} collapsed ontoggle={() => {}} />
			</div>
		</div>
	</div>

</div>
