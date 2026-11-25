<script lang="ts">
	// The bot-first sidebar: pinned tiles, bots by folder, hidden bots, then Inbox / Connectors and
	// the account menu. Chats of a bot live in the right panel, not here.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { Bot, BotFolder } from '$lib/api/types';
	import type { BotSummary } from '$lib/bots/types';
	import { app } from '$lib/state/app.svelte';
	import { bots, botHref, botLook } from '$lib/state/bots.svelte';
	import { live } from '$lib/state/live.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { openSettings, settings } from '$lib/state/settings.svelte';
	import { firstIncomplete, setupComplete, setupSteps } from '$lib/state/setup';
	import { unread } from '$lib/state/unread.svelte';
	import { errMessage } from '$lib/api/client';
	import Avatar from '../Avatar.svelte';
	import Button from '../Button.svelte';
	import Icon, { type IconName } from '../Icon.svelte';
	import Input from '../Input.svelte';
	import Logo from '../Logo.svelte';
	import Menu from '../Menu.svelte';
	import Modal from '../Modal.svelte';
	import SidebarAgents from '../SidebarAgents.svelte';
	import SidebarChannels from '../channels/SidebarChannels.svelte';
	import NewChannelModal from '../channels/NewChannelModal.svelte';
	import BotAvatar from '../bots/BotAvatar.svelte';
	import { channels } from '$lib/state/channels.svelte';
	import { channelHref } from '$lib/channels/rows';
	import { toast } from '$lib/state/toast.svelte';
	import BotListItem from '../bots/BotListItem.svelte';
	import BotTile from '../bots/BotTile.svelte';
	import FolderHeader from '../bots/FolderHeader.svelte';
	import NewBotDialog from '../bots/NewBotDialog.svelte';
	import type { SectionId } from '../settings/registry';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	const path = $derived(page.url.pathname);

	// ---- unread counts: fetched once the account data is in, refetched after a dropped connection ----
	let unreadLoaded = false;
	$effect(() => {
		if (!app.dataLoaded || unreadLoaded) return;
		unreadLoaded = true;
		void unread.load();
	});
	let wasOpen = false;
	let dropped = false;
	$effect(() => {
		const s = live.status;
		if (s === 'open') {
			if (wasOpen && dropped && app.dataLoaded) void unread.load();
			wasOpen = true;
			dropped = false;
		} else if (wasOpen && s === 'reconnecting') dropped = true;
	});

	// ---- status per bot from the live tasks: waiting beats running ----
	const statusById = $derived.by(() => {
		const threadBot = new Map(app.threads.map((t) => [t.id, bots.botOf(t)?.id]));
		const out = new Map<string, BotSummary['status']>();
		for (const t of Object.values(live.tasks)) {
			const id = t.bot_id || threadBot.get(t.thread_id);
			if (!id) continue;
			if (t.status === 'waiting') out.set(id, 'waiting');
			else if ((t.status === 'running' || t.status === 'queued') && out.get(id) !== 'waiting') out.set(id, 'running');
		}
		return out;
	});
	function summaryOf(b: Bot): BotSummary {
		return bots.summary(b, statusById.get(b.id) ?? 'idle');
	}

	// ---- search ----
	let query = $state('');
	const q = $derived(query.trim().toLowerCase());
	const searching = $derived(q.length > 0);
	function matches(b: Bot): boolean {
		if (!q) return true;
		const s = summaryOf(b);
		return [b.name, b.label, s.preview ?? ''].some((x) => (x ?? '').toLowerCase().includes(q));
	}
	const shown = $derived(bots.visible.filter(matches));
	const shownHidden = $derived(bots.hidden.filter(matches));
	const pinned = $derived(bots.pinned.filter(matches));

	const folderIds = $derived(new Set(bots.folders.map((f) => f.id)));
	const sections = $derived.by(() => {
		const out: { folder: BotFolder | null; items: Bot[]; total: number }[] = bots.folders.map((f) => ({
			folder: f,
			items: shown.filter((b) => b.folder_id === f.id),
			total: bots.visible.filter((b) => b.folder_id === f.id).length
		}));
		const inRest = (b: Bot) => !b.folder_id || !folderIds.has(b.folder_id);
		out.push({ folder: null, items: shown.filter(inRest), total: bots.visible.filter(inRest).length });
		return out.filter((s) => (searching ? s.items.length > 0 : s.folder || s.items.length > 0));
	});
	const hasFolders = $derived(bots.folders.length > 0);

	let unassignedOpen = $state(true);
	let hiddenOpen = $state(false);
	const isCollapsed = (f: BotFolder | null) => !searching && (f ? f.collapsed : hasFolders && !unassignedOpen);

	// the helpers roster nests under the current bot's row; if that row is not on screen it goes last
	const rowShown = $derived(
		sections.some((s) => !isCollapsed(s.folder) && s.items.some((b) => b.id === bots.currentId)) ||
			((hiddenOpen || searching) && shownHidden.some((b) => b.id === bots.currentId))
	);

	// ---- new bot / new folder ----
	// the dialogs below hand focus back to whatever had it when they opened: put it on the + button first
	let newBtn = $state<HTMLButtonElement | null>(null);
	let newBotOpen = $state(false);
	let newBotFolder = $state<string | null>(null);
	function openNewBot(folderId: string | null = null) {
		newBotFolder = folderId;
		newBotOpen = true;
	}
	let folderOpen = $state(false);
	let folderName = $state('');
	let folderBusy = $state(false);
	let folderErr = $state('');
	function openNewFolder() {
		folderName = '';
		folderErr = '';
		folderOpen = true;
	}
	async function createFolder(e?: Event) {
		e?.preventDefault();
		const name = folderName.trim();
		if (!name) {
			folderErr = 'Give the folder a name.';
			return;
		}
		folderBusy = true;
		try {
			await bots.createFolder(name);
			folderOpen = false;
		} catch (err) {
			folderErr = errMessage(err);
		} finally {
			folderBusy = false;
		}
	}

	// ---- folder rename / delete ----
	let renameFor = $state<BotFolder | null>(null);
	let renameName = $state('');
	let renameBusy = $state(false);
	let renameErr = $state('');
	function openRename(f: BotFolder) {
		renameFor = f;
		renameName = f.name;
		renameErr = '';
	}
	async function saveRename(e?: Event) {
		e?.preventDefault();
		const f = renameFor;
		const name = renameName.trim();
		if (!f) return;
		if (!name) {
			renameErr = 'Give the folder a name.';
			return;
		}
		renameBusy = true;
		try {
			await bots.renameFolder(f.id, name);
			renameFor = null;
		} catch (err) {
			renameErr = errMessage(err);
		} finally {
			renameBusy = false;
		}
	}
	let deleteFor = $state<BotFolder | null>(null);
	let deleteBusy = $state(false);
	async function confirmDelete() {
		const f = deleteFor;
		if (!f) return;
		deleteBusy = true;
		try {
			await bots.deleteFolder(f.id);
			deleteFor = null;
		} catch (err) {
			toast.err(err);
		} finally {
			deleteBusy = false;
		}
	}

	// ---- move a bot into a folder ----
	async function moveBot(b: Bot, folderId: string | null) {
		try {
			await bots.moveToFolder(b.id, folderId);
		} catch (err) {
			toast.err(err);
		}
	}

	// ---- archived bots: loaded once the list is, restored from the group at the bottom ----
	let archivedLoaded = false;
	$effect(() => {
		if (!bots.loaded || bots.unsupported || archivedLoaded) return;
		archivedLoaded = true;
		void bots.loadArchived();
	});
	let archivedOpen = $state(false);
	let restoring = $state<string | null>(null);
	async function restoreBot(b: Bot) {
		restoring = b.id;
		try {
			await bots.restore(b.id);
		} catch (err) {
			toast.err(err);
		} finally {
			restoring = null;
		}
	}

	// ---- new channel (the "+" menu; the Channels section has its own "+") ----
	let newChannelOpen = $state(false);

	// ---- bottom nav + account ----
	const settingsActive = $derived(settings.open);
	const steps = $derived(setupSteps(app.setup));
	const setupDone = $derived(steps.filter((s) => s.done).length);
	const showChip = $derived(app.dataLoaded && !prefs.setupDismissed && !setupComplete(steps));
	function openSection(section?: SectionId) {
		onnavigate?.();
		openSettings(section);
	}
	const accountLinks = $derived<{ href: string; label: string; icon: IconName }[]>([
		{ href: '/settings', label: 'Settings', icon: 'sliders' },
		{ href: '/servers', label: 'Servers', icon: 'server' },
		{ href: '/fleet', label: 'Fleet', icon: 'layers' },
		{ href: '/projects', label: 'Projects', icon: 'folder' },
		{ href: '/memory', label: 'Memory', icon: 'archive' },
		{ href: '/templates', label: 'Templates', icon: 'layers' },
		{ href: '/scheduled', label: 'Server jobs (legacy)', icon: 'clock' },
		...(app.isAdmin ? [{ href: '/admin', label: 'Admin', icon: 'shield' as IconName }] : [])
	]);
	async function logout() {
		onnavigate?.();
		await app.signOut();
		await goto('/', { replaceState: true });
	}

	const rowCls = 'sb-row pressable flex min-h-8 items-center gap-2 rounded-ctl px-2.5 text-[13px] [@media(pointer:coarse)]:min-h-11';
	const itemCls = 'pressable flex w-full min-h-9 items-center gap-2.5 rounded-ctl px-2.5 text-left text-sm hover:bg-hover [@media(pointer:coarse)]:min-h-11';
</script>

{#snippet botRow(b: Bot)}
	<div data-bot-id={b.id} class="group relative">
		<BotListItem bot={summaryOf(b)} href={botHref(b)} selected={bots.currentId === b.id} onclick={onnavigate} />
		<div class="absolute right-1 top-1.5">
			<Menu align="end" width="w-56">
				{#snippet trigger({ toggle, open, controls })}
					<button
						type="button"
						class="pressable grid h-7 w-7 place-items-center rounded-full bg-sidebar text-subtle hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 {open ? 'opacity-100' : 'opacity-0'}"
						aria-label="Options for {b.name}"
						aria-haspopup="menu"
						aria-expanded={open}
						aria-controls={open ? controls : undefined}
						data-testid="bot-row-menu"
						onclick={toggle}><Icon name="more" size={14} /></button
					>
				{/snippet}
				{#snippet children({ close })}
					{#each bots.folders.filter((f) => f.id !== b.folder_id) as f (f.id)}
						<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-to" data-folder-id={f.id} onclick={() => { close(); void moveBot(b, f.id); }}>
							<Icon name="folder" size={14} class="text-muted" /><span class="truncate">Move to {f.name}</span>
						</button>
					{/each}
					{#if b.folder_id && folderIds.has(b.folder_id)}
						<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-out" onclick={() => { close(); void moveBot(b, null); }}>
							<Icon name="folder" size={14} class="text-muted" />Remove from folder
						</button>
					{/if}
					{#if !bots.folders.length}
						<button type="button" role="menuitem" class={itemCls} onclick={() => { close(); openNewFolder(); }}>
							<Icon name="folder" size={14} class="text-muted" />New folder
						</button>
					{/if}
				{/snippet}
			</Menu>
		</div>
	</div>
	{#if bots.currentId === b.id}<SidebarAgents {onnavigate} />{/if}
{/snippet}

<div class="sb flex h-full w-full flex-col bg-sidebar" data-testid="bot-sidebar">
	<div class="flex h-12 shrink-0 items-center justify-between pl-4 pr-2">
		<a href="/chat" class="flex min-h-11 items-center pr-2" onclick={onnavigate} aria-label="Synus home"><Logo size={20} /></a>
		<span class="flex-1"></span>
		<a
			href="{botHref(bots.current ?? bots.default ?? 'default')}/new"
			class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
			aria-label="New chat"
			title="New thread with {bots.name} (Ctrl K)"
			data-testid="sidebar-new-chat"
			onclick={onnavigate}><Icon name="compose" size={15} /></a
		>
		<Menu align="end" width="w-52">
			{#snippet trigger({ toggle, open, controls })}
				<button
					bind:this={newBtn}
					type="button"
					class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
					aria-label="New"
					aria-haspopup="menu"
					aria-expanded={open}
					aria-controls={controls}
					data-testid="sidebar-new"
					onclick={toggle}><Icon name="plus" size={16} /></button
				>
			{/snippet}
			{#snippet children({ close })}
				<button type="button" role="menuitem" class={itemCls} onclick={() => { close(); newBtn?.focus(); openNewBot(); }}>
					<Icon name="bot" size={14} /> New bot
				</button>
				<button type="button" role="menuitem" class={itemCls} onclick={() => { close(); newBtn?.focus(); openNewFolder(); }}>
					<Icon name="folder" size={14} /> New folder
				</button>
				<button type="button" role="menuitem" class={itemCls} data-testid="sidebar-new-channel" onclick={() => { close(); newChannelOpen = true; }}>
					<Icon name="users" size={14} /> New channel
				</button>
			{/snippet}
		</Menu>
	</div>

	<div class="px-3 pb-2">
		<div class="relative">
			<Icon name="search" size={14} class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-subtle" />
			<input
				type="search"
				bind:value={query}
				aria-label="Search bots"
				placeholder="Search"
				autocomplete="off"
				class="pressable h-8 w-full rounded-ctl border border-border bg-transparent pl-8 pr-2 text-[16px] text-fg placeholder:text-subtle hover:border-input-border-hover focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-sm [@media(pointer:coarse)]:h-11"
			/>
		</div>
	</div>

	<div class="sb-body min-h-0 flex-1 overflow-y-auto overscroll-auto px-2 pb-2" data-testid="sidebar-body">
		{#if pinned.length}
			<div class="mb-2 flex flex-wrap gap-1" data-testid="pinned-bots">
				{#each pinned as b (b.id)}
					<BotTile bot={summaryOf(b)} href={botHref(b)} selected={bots.currentId === b.id} onclick={onnavigate} />
				{/each}
			</div>
		{/if}

		{#each sections as s (s.folder?.id ?? 'unassigned')}
			{@const f = s.folder}
			{@const collapsed = isCollapsed(f)}
			{@const listId = `sb-list-${f?.id ?? 'unassigned'}`}
			{#if f}
				<FolderHeader
					name={f.name}
					count={s.total}
					{collapsed}
					controls={listId}
					ontoggle={() => void bots.toggleFolder(f)}
					onadd={() => openNewBot(f.id)}
					addLabel="New bot in {f.name}"
					menuLabel="Options for folder {f.name}"
				>
					{#snippet menu({ close })}
						<button type="button" role="menuitem" class={itemCls} data-testid="folder-rename" onclick={() => { close(); openRename(f); }}>
							<Icon name="compose" size={14} class="text-muted" />Rename folder
						</button>
						<button type="button" role="menuitem" class={itemCls} data-testid="folder-delete" onclick={() => { close(); deleteFor = f; }}>
							<Icon name="trash" size={14} class="text-muted" />Delete folder
						</button>
					{/snippet}
				</FolderHeader>
			{:else if hasFolders}
				<FolderHeader name="Unassigned" count={s.total} {collapsed} controls={listId} ontoggle={() => (unassignedOpen = !unassignedOpen)} />
			{/if}
			{#if !collapsed}
				<ul id={listId} class="flex flex-col gap-px">
					{#each s.items as b (b.id)}<li>{@render botRow(b)}</li>{/each}
				</ul>
			{/if}
		{/each}

		{#if searching && !shown.length && !shownHidden.length}
			<p class="px-2.5 py-3 text-sm text-subtle">No bots match</p>
		{/if}
		{#if !searching && !bots.visible.length && !bots.hidden.length && bots.loaded}
			<p class="px-2.5 py-3 text-sm text-subtle">No bots yet. Use + to make one.</p>
		{/if}

		{#if !rowShown && bots.currentId}<SidebarAgents {onnavigate} />{/if}

		{#if bots.hidden.length && (!searching || shownHidden.length)}
			<div class="mt-2 border-t border-border pt-2" data-testid="hidden-bots">
				<FolderHeader
					name="Hidden bots"
					count={searching ? shownHidden.length : bots.hidden.length}
					collapsed={!searching && !hiddenOpen}
					controls="sb-list-hidden"
					ontoggle={() => (hiddenOpen = !hiddenOpen)}
				/>
				{#if searching || hiddenOpen}
					<ul id="sb-list-hidden" class="flex flex-col gap-px">
						{#each shownHidden as b (b.id)}<li>{@render botRow(b)}</li>{/each}
					</ul>
				{/if}
			</div>
		{/if}

		{#if bots.archived.length && !searching}
			<div class="mt-2 border-t border-border pt-2" data-testid="archived-bots">
				<FolderHeader
					name="Archived bots"
					count={bots.archived.length}
					collapsed={!archivedOpen}
					controls="sb-list-archived"
					ontoggle={() => (archivedOpen = !archivedOpen)}
				/>
				{#if archivedOpen}
					<ul id="sb-list-archived" class="flex flex-col gap-px">
						{#each bots.archived as b (b.id)}
							<li class="flex items-center gap-2.5 rounded-card px-2 py-1.5" data-testid="archived-bot-row" data-bot-id={b.id}>
								<BotAvatar look={botLook(b)} size="sm" class="shrink-0 opacity-60" />
								<span class="min-w-0 flex-1 truncate text-sm text-muted">{b.name}</span>
								<button type="button" class="pressable h-8 shrink-0 rounded-full px-3 text-sm text-accent hover:bg-hover disabled:opacity-50 [@media(pointer:coarse)]:h-11" disabled={restoring === b.id} aria-label="Restore {b.name}" data-testid="restore-bot" onclick={() => restoreBot(b)}>Restore</button>
							</li>
						{/each}
					</ul>
				{/if}
			</div>
		{/if}

		{#if !searching}<SidebarChannels {onnavigate} />{/if}
	</div>

	{#if live.status !== 'open' && live.status !== 'idle'}
		<p class="px-5 pb-2 text-xs text-subtle" role="status">
			<span class="mr-1.5 inline-block h-1.5 w-1.5 rounded-full bg-waiting" style="animation: pulse-dot 1.4s infinite"></span>
			{live.status === 'connecting' ? 'Connecting…' : 'Reconnecting…'}
		</p>
	{/if}

	{#if showChip}
		{@const next = firstIncomplete(steps)}
		<div class="px-2 pb-2">
			<button
				type="button"
				data-testid="setup-chip"
				class="sb-row pressable flex min-h-8 w-full items-center gap-2 rounded-ctl border border-border px-2.5 text-[13px] text-muted hover:border-border-strong hover:text-fg [@media(pointer:coarse)]:min-h-11"
				onclick={() => openSection(next?.section)}
			>
				<span class="h-1.5 w-1.5 rounded-full bg-accent"></span>
				<span class="flex-1 text-left">Finish setup</span>
				<span class="text-xs text-subtle">{setupDone}/{steps.length}</span>
			</button>
		</div>
	{/if}

	<nav class="space-y-px border-t border-border px-2 py-2" aria-label="Main">
		<a
			href="/activity"
			onclick={onnavigate}
			aria-current={path.startsWith('/activity') ? 'page' : undefined}
			class="{rowCls} {path.startsWith('/activity') ? 'is-on text-fg' : 'text-muted hover:text-fg'}"
		>
			<Icon name="activity" size={15} />
			<span class="flex-1">Inbox</span>
			{#if app.waitingCount > 0}
				<span class="flex h-4 min-w-4 items-center justify-center rounded-full bg-waiting px-1 text-[10px] font-semibold text-on-waiting">{app.waitingCount}<span class="sr-only"> waiting for you</span></span>
			{/if}
		</a>
		<a
			href="/settings/connectors"
			onclick={onnavigate}
			class="{rowCls} {settings.open && settings.section === 'connectors' ? 'is-on text-fg' : 'text-muted hover:text-fg'}"
			aria-current={settings.open && settings.section === 'connectors' ? 'page' : undefined}
		>
			<Icon name="plug" size={15} />
			<span class="flex-1">Connectors</span>
		</a>
	</nav>

	<div class="flex items-center gap-0.5 border-t border-border p-1.5">
		<div class="min-w-0 flex-1">
			<Menu direction="up" align="start" width="w-60">
				{#snippet trigger({ toggle, open, controls })}
					<button
						type="button"
						class="sb-row pressable flex w-full min-w-0 items-center gap-2 rounded-ctl px-1.5 py-1 text-left [@media(pointer:coarse)]:min-h-11"
						aria-haspopup="menu"
						aria-expanded={open}
						aria-controls={controls}
						data-testid="user-menu"
						onclick={toggle}
					>
						<Avatar name={app.user?.name ?? ''} size={26} />
						<span class="min-w-0 flex-1">
							<span class="block truncate text-[13px] text-fg">{app.user?.name}</span>
							<span class="block truncate text-micro text-subtle">{bots.defaultName}</span>
						</span>
					</button>
				{/snippet}
				{#snippet children({ close })}
					{#each accountLinks as l (l.href)}
						<a
							href={l.href}
							role="menuitem"
							class={itemCls}
							data-testid="user-menu-{l.label.toLowerCase()}"
							onclick={() => { close(); onnavigate?.(); }}
						>
							<Icon name={l.icon} size={14} class="text-muted" />{l.label}
						</a>
					{/each}
					<div class="my-1 border-t border-border"></div>
					<button type="button" role="menuitem" class={itemCls} data-testid="user-menu-logout" onclick={() => { close(); void logout(); }}>
						<Icon name="logout" size={14} class="text-muted" />Log out
					</button>
				{/snippet}
			</Menu>
		</div>
		<button
			type="button"
			class="sb-row pressable flex h-8 w-8 shrink-0 items-center justify-center rounded-ctl text-muted hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
			aria-label={theme.value === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
			onclick={() => theme.toggle()}
		>
			<Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={15} />
		</button>
		<button
			type="button"
			onclick={() => openSection()}
			aria-label="Settings"
			aria-haspopup="dialog"
			data-testid="settings-open"
			class="sb-row pressable flex h-8 w-8 shrink-0 items-center justify-center rounded-ctl hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 {settingsActive ? 'is-on text-fg' : 'text-muted'}"
		>
			<Icon name="sliders" size={15} />
		</button>
	</div>
</div>

<NewBotDialog bind:open={newBotOpen} folderId={newBotFolder} />

<NewChannelModal
	open={newChannelOpen}
	onclose={() => (newChannelOpen = false)}
	oncreated={(c) => {
		newChannelOpen = false;
		channels.upsert(c);
		app.refreshThreadsSoon();
		onnavigate?.();
		void goto(channelHref(c.id));
	}}
/>

<Modal open={!!renameFor} title="Rename folder" width="max-w-sm" onclose={() => (renameFor = null)}>
	<form onsubmit={saveRename} novalidate>
		<Input label="Name" bind:value={renameName} required autocomplete="off" error={renameErr || undefined} />
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Save</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (renameFor = null)}>Cancel</Button>
		<Button variant="primary" loading={renameBusy} onclick={() => saveRename()}>Save</Button>
	{/snippet}
</Modal>

<Modal open={!!deleteFor} title="Delete folder" width="max-w-sm" onclose={() => (deleteFor = null)}>
	<p class="text-sm text-muted">
		Delete “{deleteFor?.name}”? Its bots are not deleted. They move to Unassigned.
	</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (deleteFor = null)}>Cancel</Button>
		<Button variant="danger" loading={deleteBusy} onclick={confirmDelete}>Delete folder</Button>
	{/snippet}
</Modal>

<Modal open={folderOpen} title="New folder" width="max-w-sm" onclose={() => (folderOpen = false)}>
	<form onsubmit={createFolder} novalidate>
		<Input label="Name" bind:value={folderName} required autocomplete="off" placeholder="Work" error={folderErr || undefined} />
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Create folder</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (folderOpen = false)}>Cancel</Button>
		<Button variant="primary" loading={folderBusy} onclick={() => createFolder()}>Create folder</Button>
	{/snippet}
</Modal>

<style>
	.sb :global(.sb-row:hover) {
		background: var(--row-hover);
	}
	.sb :global(.sb-row.is-on) {
		background: var(--row-on);
	}
</style>
