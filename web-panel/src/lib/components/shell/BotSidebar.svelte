<script lang="ts">
	// The bot-first sidebar: the main bot and its chats, then Projects (each with its bots and
	// chats), then any other bots (pinned tiles, folders, hidden), Channels, Inbox / Connectors and
	// the account menu. Helper agents show up under the bot or project they work for, only while
	// they run. Archived bots are in Settings > Bots.
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { Bot, BotFolder, Project, Thread } from '$lib/api/types';
	import type { BotSummary } from '$lib/bots/types';
	import { app } from '$lib/state/app.svelte';
	import { bots, botHref, threadHref, plainPreview } from '$lib/state/bots.svelte';
	import { sidebarProjects } from '$lib/state/sidebarProjects.svelte';
	import { api } from '$lib/api';
	import { ms } from '$lib/util/time';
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
	import HelperTree from './HelperTree.svelte';
	import SidebarChannels from '../channels/SidebarChannels.svelte';
	import NewChannelModal from '../channels/NewChannelModal.svelte';
	import { sidebarRail } from '$lib/state/sidebarRail.svelte';
	import { channels } from '$lib/state/channels.svelte';
	import { channelHref } from '$lib/channels/rows';
	import { toast } from '$lib/state/toast.svelte';
	import BotListItem from '../bots/BotListItem.svelte';
	import BotTile from '../bots/BotTile.svelte';
	import FolderHeader from '../bots/FolderHeader.svelte';
	import ProjectSection from './ProjectSection.svelte';
	import NewBotDialog from '../bots/NewBotDialog.svelte';
	import type { SectionId } from '../settings/registry';

	interface Props {
		onnavigate?: () => void;
		/** the desktop aside: may collapse to the avatar rail */
		railable?: boolean;
	}
	let { onnavigate, railable = false }: Props = $props();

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
	// the main bot sits on top; bots in a (live) project sit under it; the rest are "Other bots"
	const mainBot = $derived(bots.default);
	const projects = $derived(app.activeProjects);
	const projectIds = $derived(new Set(projects.map((p) => p.id)));
	const mainShown = $derived(!!mainBot && !mainBot.archived_at && matches(mainBot));
	const shown = $derived(bots.outsideProjects(projectIds).filter(matches));
	const shownHidden = $derived(bots.hidden.filter(matches));
	const pinned = $derived(shown.filter((b) => b.pinned));

	const byRecent = (a: Thread, b: Thread) => ms(b.updated_at) - ms(a.updated_at);
	const isChat = (t: Thread) => t.kind !== 'routine' && t.kind !== 'channel';
	const chatMatches = (t: Thread) => !q || (t.title ?? '').toLowerCase().includes(q);
	function chatsOfProject(p: Project): Thread[] {
		return app.threads.filter((t) => t.project_id === p.id && isChat(t) && chatMatches(t)).sort(byRecent);
	}
	/** the main bot's own chats: its topics outside any project (its main chat is the row itself) */
	const mainChats = $derived(
		mainBot
			? bots
					.threadsOf(mainBot.id)
					.filter((t) => t.kind !== 'dm' && !(t.project_id && projectIds.has(t.project_id)) && chatMatches(t))
					.sort(byRecent)
			: []
	);
	const projectRows = $derived(
		projects
			.map((p) => ({ project: p, items: bots.inProject(p.id).filter(matches), chats: chatsOfProject(p) }))
			.filter((r) => !searching || r.items.length > 0 || r.chats.length > 0 || r.project.name.toLowerCase().includes(q))
	);
	const MAIN_CHATS = 5;
	let mainChatsAll = $state(false);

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
	const projectsOpen = $derived(searching || sidebarProjects.isOpen('projects', true));
	const otherOpen = $derived(searching || sidebarProjects.isOpen('other-bots', true));
	const chatsOpen = $derived(searching || sidebarProjects.isOpen('chats', true));
	/** a project opens by default when the bot or chat on screen belongs to it */
	function projectHasCurrent(projectId: string): boolean {
		if (bots.current?.project_id === projectId) return true;
		const tid = page.params.id;
		return !!tid && app.threads.some((t) => t.id === tid && t.project_id === projectId);
	}

	// ---- new bot / new folder ----
	// the dialogs below hand focus back to whatever had it when they opened: put it on the + button first
	let newBtn = $state<HTMLButtonElement | null>(null);
	let newBotOpen = $state(false);
	let newBotFolder = $state<string | null>(null);
	function openNewBot(folderId: string | null = null, projectId: string | null = null) {
		newBotFolder = folderId;
		newBotProject = projectId;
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

	// ---- new project (name only; the full form is on /projects) ----
	let newBotProject = $state<string | null>(null);
	let projectOpen = $state(false);
	let projectName = $state('');
	let projectBusy = $state(false);
	let projectErr = $state('');
	function openNewProject() {
		projectName = '';
		projectErr = '';
		projectOpen = true;
	}
	async function createProject(e?: Event) {
		e?.preventDefault();
		const name = projectName.trim();
		if (!name) {
			projectErr = 'Give the project a name.';
			return;
		}
		projectBusy = true;
		try {
			const p = await api.createProject({ name });
			await app.refreshProjects();
			projectOpen = false;
			sidebarProjects.open = { ...sidebarProjects.open, [`project:${p.id}`]: true };
			toast.ok(`Project “${name}” created`);
		} catch (err) {
			projectErr = errMessage(err);
		} finally {
			projectBusy = false;
		}
	}
	async function moveToProject(b: Bot, projectId: string | null) {
		try {
			await bots.moveToProject(b.id, projectId);
		} catch (err) {
			toast.err(err);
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

	// ---- bot actions: pin, rename, hide, archive (same calls as the rest of the app) ----
	async function patchBot(b: Bot, p: Parameters<typeof bots.patch>[1]) {
		try {
			await bots.patch(b.id, p);
		} catch (err) {
			toast.err(err);
		}
	}
	async function makeMain(b: Bot) {
		try {
			await bots.makeMain(b.id);
			toast.ok(`${b.name} is now your main bot`);
		} catch (err) {
			toast.err(err);
		}
	}
	// "Delete bot": it leaves the sidebar and stops answering, like clearing a helper. The hub keeps
	// it archived (its chats and memory stay) so Settings > Bots can still bring it back.
	// ---- delete a chat (the trash button on a Chats row) ----
	let deleteChatFor = $state<Thread | null>(null);
	let deleteChatBusy = $state(false);
	async function confirmDeleteChat() {
		const t = deleteChatFor;
		if (!t || deleteChatBusy) return;
		deleteChatBusy = true;
		try {
			await api.deleteThread(t.id);
			app.threads = app.threads.filter((x) => x.id !== t.id);
			live.removeThread(t.id);
			deleteChatFor = null;
			if (page.params.id === t.id) void goto(mainBot ? `${botHref(mainBot)}/new` : '/');
		} catch (e) {
			toast.err(e);
		} finally {
			deleteChatBusy = false;
		}
	}

	let deleteBotFor = $state<Bot | null>(null);
	let deleteBotBusy = $state(false);
	// deleting the main bot first needs a new main bot: the hub refuses to archive the default (409)
	let successorId = $state('');
	const successors = $derived(deleteBotFor?.is_default ? bots.active.filter((x) => x.id !== deleteBotFor?.id) : []);
	function askDeleteBot(b: Bot) {
		successorId = b.is_default ? (bots.active.find((x) => x.id !== b.id)?.id ?? '') : '';
		deleteBotFor = b;
	}
	async function confirmDeleteBot() {
		const b = deleteBotFor;
		if (!b) return;
		const next = b.is_default ? bots.active.find((x) => x.id === successorId) : undefined;
		if (b.is_default && !next) return;
		deleteBotBusy = true;
		try {
			const wasOnScreen = bots.currentId === b.id;
			if (next) await bots.makeMain(next.id);
			await bots.archive(b.id);
			deleteBotFor = null;
			toast.ok(next ? `${b.name} deleted; ${next.name} is your main bot` : `${b.name} deleted`);
			if (wasOnScreen) {
				onnavigate?.();
				void goto(next ? botHref(next) : botHref(bots.default ?? 'default'));
			}
		} catch (err) {
			toast.err(err);
		} finally {
			deleteBotBusy = false;
		}
	}
	// inline rename (double-click the name, or Rename in the menu); a bot with no row on screen gets a dialog
	let renamingId = $state<string | null>(null);
	let renameBotFor = $state<Bot | null>(null);
	let renameBotName = $state('');
	/** the row's link for a bot, to put focus back on after an inline edit */
	function rowLink(id: string): HTMLElement | null {
		return bodyEl?.querySelector<HTMLElement>(`[data-bot-id="${CSS.escape(id)}"] a`) ?? null;
	}
	async function saveBotName(b: Bot, name: string | null) {
		const inline = renamingId === b.id;
		renamingId = null;
		renameBotFor = null;
		if (inline) {
			await tick();
			// only when focus fell to the page; a blur toward another control keeps its target
			const a = document.activeElement;
			if (!a || a === document.body) rowLink(b.id)?.focus();
		}
		if (name && name !== b.name) await patchBot(b, { name });
	}
	function startBotRename(b: Bot) {
		if (bodyEl?.querySelector(`[data-bot-id="${CSS.escape(b.id)}"] [data-testid="bot-row"]`)) renamingId = b.id;
		else {
			renameBotName = b.name;
			renameBotFor = b;
		}
	}

	// ---- right-click / long-press menu on a bot row or tile ----
	let ctx = $state<{ bot: Bot; x: number; y: number } | null>(null);
	let ctxEl = $state<HTMLDivElement | null>(null);
	let ctxOpener: HTMLElement | null = null;
	/** close the menu; with `restore` focus goes back to what opened it (if still on the page) */
	function closeCtx(restore = false) {
		const o = ctxOpener;
		ctx = null;
		ctxOpener = null;
		if (restore && o?.isConnected) o.focus();
	}
	function ctxMenu(node: HTMLElement) {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let sx = 0;
		let sy = 0;
		let fired = false;
		const open = (x: number, y: number) => {
			const b = bots.byId(node.dataset.botId);
			if (!b) return;
			const a = document.activeElement;
			ctxOpener = (a && a !== document.body ? (a as HTMLElement) : node.querySelector<HTMLElement>('a, button')) ?? null;
			ctx = { bot: b, x, y };
		};
		const clear = () => clearTimeout(timer);
		const oncontextmenu = (e: MouseEvent) => {
			e.preventDefault();
			open(e.clientX, e.clientY);
		};
		const ondown = (e: PointerEvent) => {
			if (e.pointerType !== 'touch') return;
			sx = e.clientX;
			sy = e.clientY;
			fired = false;
			clearTimeout(resetTimer);
			clear();
			timer = setTimeout(() => {
				fired = true;
				open(sx, sy);
			}, 550);
		};
		const onmove = (e: PointerEvent) => {
			if (Math.abs(e.clientX - sx) > 10 || Math.abs(e.clientY - sy) > 10) clear();
		};
		let resetTimer: ReturnType<typeof setTimeout> | undefined;
		// the click that ends a long press arrives right after pointerup; swallow only that one
		const onup = () => {
			clear();
			if (!fired) return;
			clearTimeout(resetTimer);
			resetTimer = setTimeout(() => (fired = false), 400);
		};
		const oncancel = () => {
			clear();
			clearTimeout(resetTimer);
			fired = false;
		};
		const onclickCap = (e: MouseEvent) => {
			if (!fired) return;
			fired = false;
			e.preventDefault();
			e.stopPropagation();
		};
		node.addEventListener('contextmenu', oncontextmenu);
		node.addEventListener('pointerdown', ondown);
		node.addEventListener('pointermove', onmove);
		node.addEventListener('pointerup', onup);
		node.addEventListener('pointercancel', oncancel);
		node.addEventListener('click', onclickCap, true);
		return {
			destroy() {
				clear();
				clearTimeout(resetTimer);
				node.removeEventListener('contextmenu', oncontextmenu);
				node.removeEventListener('pointerdown', ondown);
				node.removeEventListener('pointermove', onmove);
				node.removeEventListener('pointerup', onup);
				node.removeEventListener('pointercancel', oncancel);
				node.removeEventListener('click', onclickCap, true);
			}
		};
	}
	$effect(() => {
		if (ctx && ctxEl) ctxEl.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
	});
	function ctxKey(e: KeyboardEvent) {
		if (!ctx) return;
		if (e.key === 'Escape') {
			closeCtx(true);
			return;
		}
		if (e.key === 'Tab') {
			e.preventDefault();
			closeCtx(true);
			return;
		}
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
		const its = [...(ctxEl?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
		const i = its.indexOf(document.activeElement as HTMLElement);
		e.preventDefault();
		if (e.key === 'Home') its[0]?.focus();
		else if (e.key === 'End') its[its.length - 1]?.focus();
		else its[(i + (e.key === 'ArrowDown' ? 1 : -1) + its.length) % its.length]?.focus();
	}
	function ctxOutside(e: PointerEvent) {
		if (ctx && !(e.target as Element | null)?.closest('[data-testid="bot-ctx-menu"]')) closeCtx();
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
	const accountLinks = $derived<{ href: string; label: string; icon: IconName; badge?: number }[]>([
		{ href: '/activity', label: 'Inbox', icon: 'activity', badge: app.waitingCount },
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

	// ---- collapsed rail (desktop sidebar only): the layout narrows its aside from sidebarRail ----
	const railOk = $derived(railable);
	const rail = $derived(sidebarRail.on);
	const compact = $derived(railOk && rail);
	const setRail = (v: boolean) => sidebarRail.set(v);
	const railBots = $derived([...pinned, ...shown.filter((b) => !pinned.some((p) => p.id === b.id))]);

	// ---- "More unreads" pill: unread rows below the visible part of the list ----
	let bodyEl = $state<HTMLDivElement | null>(null);
	let moreBelow = $state(false);
	const UNREAD_SEL = '[data-testid="bot-row-unread"], [data-testid="channel-row-unread"], [data-compact] [data-testid="bot-avatar-unread"]';
	function unreadBelow(): HTMLElement | null {
		if (!bodyEl) return null;
		const edge = bodyEl.getBoundingClientRect().bottom;
		for (const el of bodyEl.querySelectorAll<HTMLElement>(UNREAD_SEL)) {
			if (el.getBoundingClientRect().top >= edge - 4) return el;
		}
		return null;
	}
	function measure() {
		moreBelow = unreadBelow() !== null;
	}
	function jumpToUnread() {
		const calm = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
		const target = unreadBelow();
		if (!target) return;
		target.scrollIntoView({ block: 'center', behavior: calm ? 'auto' : 'smooth' });
		// keyboard users land on the row they were sent to, without a second scroll jump
		const row = target.closest<HTMLElement>('a, button') ?? target.closest<HTMLElement>('li, [data-bot-id]')?.querySelector<HTMLElement>('a, button');
		row?.focus({ preventScroll: true });
	}
	$effect(() => {
		const el = bodyEl;
		if (!el) return;
		const raf = () => requestAnimationFrame(measure);
		el.addEventListener('scroll', measure, { passive: true });
		const ro = new ResizeObserver(raf);
		ro.observe(el);
		const mo = new MutationObserver(raf);
		mo.observe(el, { childList: true, subtree: true });
		raf();
		return () => {
			el.removeEventListener('scroll', measure);
			ro.disconnect();
			mo.disconnect();
		};
	});

	const rowCls = 'sb-row pressable flex min-h-8 items-center gap-2 rounded-ctl px-2.5 text-[13px] [@media(pointer:coarse)]:min-h-11';
	const itemCls = 'pressable flex w-full min-h-9 items-center gap-2.5 rounded-ctl px-2.5 text-left text-sm hover:bg-hover [@media(pointer:coarse)]:min-h-11';
</script>

{#snippet newMenu(mode: 'full' | 'rail')}
	<Menu align={mode === 'rail' ? 'start' : 'end'} width="w-52">
		{#snippet trigger({ toggle, open, controls })}
			<button
				bind:this={newBtn}
				type="button"
				class="pressable grid place-items-center rounded-full text-muted hover:bg-hover hover:text-fg {mode === 'rail' ? 'h-9 w-9 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11' : 'h-8 w-8 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11'}"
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
			<button type="button" role="menuitem" class={itemCls} data-testid="sidebar-new-channel" onclick={() => { close(); newChannelOpen = true; }}>
				<Icon name="users" size={14} /> New channel
			</button>
			<button type="button" role="menuitem" class={itemCls} onclick={() => { close(); newBtn?.focus(); openNewFolder(); }}>
				<Icon name="folder" size={14} /> New folder
			</button>
			<button type="button" role="menuitem" class={itemCls} data-testid="sidebar-new-project" onclick={() => { close(); newBtn?.focus(); openNewProject(); }}>
				<Icon name="layers" size={14} /> New project
			</button>
		{/snippet}
	</Menu>
{/snippet}

{#snippet accountItems(close: () => void)}
	{#each accountLinks as l (l.href)}
		<a
			href={l.href}
			role="menuitem"
			class={itemCls}
			data-testid="user-menu-{l.label.toLowerCase()}"
			onclick={() => { close(); onnavigate?.(); }}
		>
			<Icon name={l.icon} size={14} class="text-muted" /><span class="flex-1">{l.label}</span>
			{#if l.badge && l.badge > 0}
				<span class="flex h-4 min-w-4 items-center justify-center rounded-full bg-waiting px-1 text-[10px] font-semibold text-on-waiting">{l.badge}<span class="sr-only"> waiting for you</span></span>
			{/if}
		</a>
	{/each}
	<div class="my-1 border-t border-border"></div>
	<button type="button" role="menuitem" class={itemCls} data-testid="user-menu-logout" onclick={() => { close(); void logout(); }}>
		<Icon name="logout" size={14} class="text-muted" />Log out
	</button>
{/snippet}

{#snippet botActions(b: Bot, close: () => void)}
	<button type="button" role="menuitem" class={itemCls} data-testid="bot-pin" onclick={() => { close(); void patchBot(b, { pinned: !b.pinned }); }}>
		<Icon name={b.pinned ? 'pin-off' : 'pin'} size={14} class="text-muted" />{b.pinned ? 'Unpin' : 'Pin'}
	</button>
	<button type="button" role="menuitem" class={itemCls} data-testid="bot-rename" onclick={() => { close(); startBotRename(b); }}>
		<Icon name="compose" size={14} class="text-muted" />Rename
	</button>
	{#if !b.is_default}
		{#each projects.filter((x) => x.id !== b.project_id) as pr (pr.id)}
			<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-to-project" data-project-id={pr.id} onclick={() => { close(); void moveToProject(b, pr.id); }}>
				<Icon name="layers" size={14} class="text-muted" /><span class="truncate">Move to project {pr.name}</span>
			</button>
		{/each}
		{#if b.project_id && projectIds.has(b.project_id)}
			<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-out-project" onclick={() => { close(); void moveToProject(b, null); }}>
				<Icon name="layers" size={14} class="text-muted" />Remove from project
			</button>
		{/if}
	{/if}
	{#each b.is_default ? [] : bots.folders.filter((f) => f.id !== b.folder_id) as f (f.id)}
		<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-to" data-folder-id={f.id} onclick={() => { close(); void moveBot(b, f.id); }}>
			<Icon name="folder" size={14} class="text-muted" /><span class="truncate">Move to {f.name}</span>
		</button>
	{/each}
	{#if !b.is_default && b.folder_id && folderIds.has(b.folder_id)}
		<button type="button" role="menuitem" class={itemCls} data-testid="bot-move-out" onclick={() => { close(); void moveBot(b, null); }}>
			<Icon name="folder" size={14} class="text-muted" />Remove from folder
		</button>
	{/if}
	{#if !b.is_default && !bots.folders.length}
		<button type="button" role="menuitem" class={itemCls} onclick={() => { close(); openNewFolder(); }}>
			<Icon name="folder" size={14} class="text-muted" />New folder
		</button>
	{/if}
	{#if !b.is_default && !b.archived_at}
		<button type="button" role="menuitem" class={itemCls} data-testid="bot-make-main" onclick={() => { close(); void makeMain(b); }}>
			<Icon name="check" size={14} class="text-muted" />Make main bot
		</button>
	{/if}
	{#if !b.is_default}
		<button type="button" role="menuitem" class={itemCls} data-testid="bot-hide" onclick={() => { close(); void patchBot(b, { hidden: !b.hidden }); }}>
			<Icon name={b.hidden ? 'eye' : 'eye-off'} size={14} class="text-muted" />{b.hidden ? 'Show in sidebar' : 'Hide'}
		</button>
	{/if}
	{#if !b.archived_at}
		{@const onlyBot = b.is_default && bots.active.filter((x) => x.id !== b.id).length === 0}
		<div class="my-1 border-t border-border"></div>
		<button
			type="button"
			role="menuitem"
			class="{itemCls} text-danger {onlyBot ? 'opacity-50' : ''}"
			data-testid="bot-delete"
			disabled={onlyBot}
			title={onlyBot ? 'Make another bot first' : undefined}
			onclick={() => { close(); askDeleteBot(b); }}
		>
			<Icon name="trash" size={14} />Delete bot
		</button>
	{/if}
{/snippet}

{#snippet botRow(b: Bot)}
	<div data-bot-id={b.id} class="group relative [-webkit-touch-callout:none]" use:ctxMenu>
		<BotListItem
			bot={summaryOf(b)}
			href={botHref(b)}
			selected={bots.currentId === b.id}
			onclick={onnavigate}
			renaming={renamingId === b.id}
			reserveMenu
			onrename={(n) => void saveBotName(b, n)}
			onrequestrename={() => startBotRename(b)}
		/>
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
						{@render botActions(b, close)}
					{/snippet}
			</Menu>
		</div>
	</div>
	<!-- helpers of this bot: only while working, or failed and not cleared yet -->
	<HelperTree botId={b.id} outsideProjects {onnavigate} />
{/snippet}

<div class="sb flex h-full w-full flex-col bg-sidebar" data-testid="bot-sidebar" data-rail={compact || undefined}>
{#if compact}
	<div class="flex shrink-0 flex-col items-center gap-1 pb-1 pt-2">
		<button
			type="button"
			class="pressable grid h-9 w-9 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
			aria-label="Expand sidebar"
			title="Expand sidebar"
			data-testid="sidebar-expand"
			onclick={() => setRail(false)}><Icon name="sidebar-right" size={16} class="-scale-x-100" /></button
		>
		{@render newMenu('rail')}
	</div>
	<div class="relative min-h-0 flex-1">
		<div class="sb-body flex h-full flex-col items-center gap-1 overflow-y-auto overscroll-auto px-1 pb-2" data-testid="sidebar-body" bind:this={bodyEl}>
			{#each railBots as b (b.id)}
				<BotListItem compact bot={summaryOf(b)} href={botHref(b)} selected={bots.currentId === b.id} onclick={onnavigate} />
			{/each}
			{#if !searching}<SidebarChannels {onnavigate} compact />{/if}
		</div>
		{#if moreBelow}
			<button type="button" class="pressable absolute bottom-2 left-1/2 grid h-8 w-8 -translate-x-1/2 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 place-items-center rounded-full bg-inverse text-on-inverse shadow-pop" aria-label="More unreads" data-testid="more-unreads" onclick={jumpToUnread}><Icon name="arrow-up" size={14} class="rotate-180" /></button>
		{/if}
	</div>
	<div class="flex flex-col items-center gap-1 border-t border-border py-2">
		<a
			href="/settings/connectors"
			onclick={onnavigate}
			class="sb-row pressable grid h-9 w-9 place-items-center rounded-full text-muted hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
			aria-label="Connectors"
			title="Connectors"><Icon name="plug" size={16} /></a
		>
		<Menu direction="up" align="start" width="w-60">
			{#snippet trigger({ toggle, open, controls })}
				<button type="button" class="pressable grid h-9 w-9 place-items-center rounded-full [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11" aria-label="Account menu" aria-haspopup="menu" aria-expanded={open} aria-controls={controls} onclick={toggle}>
					<Avatar name={app.user?.name ?? ''} size={26} />
				</button>
			{/snippet}
			{#snippet children({ close })}{@render accountItems(close)}{/snippet}
		</Menu>
	</div>
{:else}
	<div class="flex h-12 shrink-0 items-center gap-0.5 pl-4 pr-2">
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
		{@render newMenu('full')}
		{#if railOk}
			<button
				type="button"
				class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11"
				aria-label="Collapse sidebar"
				title="Collapse sidebar"
				data-testid="sidebar-collapse"
				onclick={() => setRail(true)}><Icon name="sidebar-right" size={16} class="-scale-x-100" /></button
			>
		{/if}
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
				class="pressable h-8 w-full rounded-ctl border border-transparent bg-raised pl-8 pr-2 text-[16px] text-fg placeholder:text-subtle hover:border-input-border-hover focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-sm [@media(pointer:coarse)]:h-11"
			/>
		</div>
	</div>

	<div class="relative min-h-0 flex-1" role="navigation" aria-label="Main">
	<div class="sb-body h-full overflow-y-auto overscroll-auto px-2 pb-2" data-testid="sidebar-body" bind:this={bodyEl}>
		<!-- Bots: the main bot first, then every bot outside a project (pinned tiles, folders) -->
		{#if mainShown || shown.length || !searching}
			<div data-testid="bots-group">
				<FolderHeader
					name="Bots"
					count={(mainShown ? 1 : 0) + shown.length}
					collapsed={!otherOpen}
					controls="sb-bots"
					ontoggle={() => sidebarProjects.toggle('other-bots', true)}
					onadd={() => openNewBot()}
					addLabel="New bot"
				/>
				{#if otherOpen}
					<div id="sb-bots" class="flex flex-col gap-px">
						{#if mainBot && mainShown}
							<div data-testid="main-bot">{@render botRow(mainBot)}</div>
						{/if}
						{#if shown.length || hasFolders}
							<div data-testid="other-bots">
								{#if pinned.length}
									<div class="my-1 grid grid-cols-[repeat(auto-fill,minmax(66px,1fr))] justify-items-center gap-1" data-testid="pinned-bots">
										{#each pinned as b (b.id)}
											<div data-bot-id={b.id} use:ctxMenu class="group relative flex w-full justify-center [-webkit-touch-callout:none]">
												<BotTile bot={summaryOf(b)} href={botHref(b)} selected={bots.currentId === b.id} onclick={onnavigate} />
												<div class="absolute right-0 top-0">
													<Menu align="end" width="w-56">
														{#snippet trigger({ toggle, open, controls })}
															<button
																type="button"
																class="pressable grid h-6 w-6 place-items-center rounded-full bg-sidebar text-subtle hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 {open ? 'opacity-100' : 'opacity-0'}"
																aria-label="Options for {b.name}"
																aria-haspopup="menu"
																aria-expanded={open}
																aria-controls={open ? controls : undefined}
																data-testid="bot-tile-menu"
																onclick={toggle}><Icon name="more" size={12} /></button
															>
														{/snippet}
														{#snippet children({ close })}
															{@render botActions(b, close)}
														{/snippet}
													</Menu>
												</div>
											</div>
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
											class="pl-2"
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
										<FolderHeader name="Unassigned" count={s.total} {collapsed} controls={listId} ontoggle={() => (unassignedOpen = !unassignedOpen)} class="pl-2" />
									{/if}
									{#if !collapsed}
										<ul id={listId} role="list" class="flex flex-col gap-px">
											{#each s.items.filter((b) => !b.pinned) as b (b.id)}<li>{@render botRow(b)}</li>{/each}
										</ul>
									{/if}
								{/each}
							</div>
						{/if}
					</div>
				{/if}
			</div>
		{/if}

		<!-- Chats: the main bot's conversations (other bots keep theirs on their own page) -->
		{#if mainBot && mainChats.length}
			{@const shownMain = mainChatsAll || searching ? mainChats : mainChats.slice(0, MAIN_CHATS)}
			<div class="mt-2 border-t border-border pt-2" data-testid="main-bot-chats-group">
				<FolderHeader
					name="Chats"
					count={mainChats.length}
					collapsed={!chatsOpen}
					controls="sb-chats"
					ontoggle={() => sidebarProjects.toggle('chats', true)}
					onadd={() => { onnavigate?.(); void goto(`${botHref(mainBot)}/new`); }}
					addLabel="New chat with {mainBot.name}"
				/>
				{#if chatsOpen}
					<ul id="sb-chats" role="list" class="flex flex-col gap-px" data-testid="main-bot-chats">
						{#each shownMain as t (t.id)}
							{@const n = unread.count(t.id)}
							<li class="group/chat relative">
								<a
									href={threadHref(mainBot.id, t.id)}
									onclick={onnavigate}
									aria-current={page.params.id === t.id ? 'page' : undefined}
									class="sb-row pressable flex min-h-8 items-center gap-2 rounded-ctl pl-2.5 pr-8 text-[13px] [@media(pointer:coarse)]:min-h-11 {page.params.id === t.id ? 'is-on text-fg' : 'text-muted hover:text-fg'}"
									data-testid="main-bot-chat"
								>
									<span class="min-w-0 flex-1 truncate">{plainPreview(t.title) || 'New chat'}</span>
									{#if n > 0}<span class="rounded-full bg-accent px-1.5 text-[10px] font-semibold text-on-accent">{n > 9 ? '9+' : n}<span class="sr-only"> unread</span></span>{/if}
								</a>
								<button
									type="button"
									class="pressable absolute right-1 top-1/2 grid h-6 w-6 -translate-y-1/2 place-items-center rounded-md text-subtle opacity-0 hover:bg-hover hover:text-danger focus-visible:opacity-100 group-hover/chat:opacity-100 [@media(pointer:coarse)]:h-9 [@media(pointer:coarse)]:w-9 [@media(pointer:coarse)]:opacity-100"
									aria-label="Delete chat: {plainPreview(t.title) || 'New chat'}"
									title="Delete chat"
									onclick={() => (deleteChatFor = t)}
									data-testid="main-bot-chat-delete"
								>
									<Icon name="trash" size={13} />
								</button>
							</li>
						{/each}
					</ul>
					{#if !searching && mainChats.length > MAIN_CHATS}
						<button type="button" class="pressable ml-2.5 min-h-8 text-meta text-subtle hover:text-fg [@media(pointer:coarse)]:min-h-11" onclick={() => (mainChatsAll = !mainChatsAll)} data-testid="main-chats-more">
							{mainChatsAll ? 'Show fewer' : `Show ${mainChats.length - MAIN_CHATS} more`}
						</button>
					{/if}
				{/if}
			</div>
		{/if}

		<!-- Projects: each one lists its bots and chats; with none yet, only the header and its "+" -->
		{#if !searching || projectRows.length}
			<div class="mt-2 border-t border-border pt-2" data-testid="projects-group">
				<FolderHeader
					name="Projects"
					count={projects.length}
					collapsed={!projectsOpen || !projects.length}
					controls="sb-projects"
					ontoggle={() => (projects.length ? sidebarProjects.toggle('projects', true) : openNewProject())}
					onadd={openNewProject}
					addLabel="New project"
				/>
				{#if projectsOpen && projects.length}
					<div id="sb-projects" class="flex flex-col gap-0.5">
						{#each projectRows as r (r.project.id)}
							<ProjectSection
								project={r.project}
								items={r.items}
								chats={r.chats}
								{botRow}
								{searching}
								openByDefault={projectHasCurrent(r.project.id)}
								onaddbot={() => openNewBot(null, r.project.id)}
								{onnavigate}
							>
								{#snippet helpers()}
									<HelperTree projectId={r.project.id} {onnavigate} />
								{/snippet}
							</ProjectSection>
						{/each}
					</div>
				{/if}
			</div>
		{/if}

		{#if searching && !mainShown && !shown.length && !shownHidden.length && !projectRows.length}
			<p class="px-2.5 py-3 text-sm text-subtle">No bots match</p>
		{/if}
		{#if !searching && !bots.visible.length && !bots.hidden.length && bots.loaded}
			<p class="px-2.5 py-3 text-sm text-subtle">No bots yet. Use + to make one.</p>
		{/if}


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
					<ul id="sb-list-hidden" role="list" class="flex flex-col gap-px">
						{#each shownHidden as b (b.id)}<li>{@render botRow(b)}</li>{/each}
					</ul>
				{/if}
			</div>
		{/if}

		{#if !searching}<SidebarChannels {onnavigate} />{/if}
	</div>
	{#if moreBelow}
		<button
			type="button"
			class="pressable absolute bottom-3 left-1/2 flex h-8 -translate-x-1/2 items-center gap-1.5 rounded-full bg-inverse px-3 text-meta font-medium text-on-inverse shadow-pop [@media(pointer:coarse)]:h-11"
			data-testid="more-unreads"
			onclick={jumpToUnread}><Icon name="arrow-up" size={12} class="rotate-180" />More unreads</button
		>
	{/if}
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
				{#snippet children({ close })}{@render accountItems(close)}{/snippet}
			</Menu>
		</div>
		<a
			href="/settings/connectors"
			onclick={onnavigate}
			aria-label="Connect apps"
			title="Connect apps"
			data-testid="sidebar-connectors"
			aria-current={settings.open && settings.section === 'connectors' ? 'page' : undefined}
			class="sb-row pressable flex h-8 w-8 shrink-0 items-center justify-center rounded-ctl hover:text-fg [@media(pointer:coarse)]:h-11 [@media(pointer:coarse)]:w-11 {settings.open && settings.section === 'connectors' ? 'is-on text-fg' : 'text-muted'}"
		>
			<Icon name="plug" size={15} />
		</a>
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
{/if}
</div>

<svelte:window onkeydown={ctxKey} onpointerdown={ctxOutside} onresize={() => closeCtx()} />

{#if ctx}
	{@const c = ctx}
	<div
		bind:this={ctxEl}
		role="menu"
		aria-label="Options for {c.bot.name}"
		data-testid="bot-ctx-menu"
		class="fixed z-popover max-h-[calc(100dvh-1rem)] w-56 overflow-y-auto rounded-card border border-border bg-raised p-1 shadow-pop"
		style="left:{Math.max(8, Math.min(c.x, (typeof innerWidth === 'number' ? innerWidth : 1000) - 232))}px;top:{Math.max(8, Math.min(c.y, (typeof innerHeight === 'number' ? innerHeight : 800) - 300))}px"
	>
		{@render botActions(c.bot, () => closeCtx(true))}
	</div>
{/if}

<Modal open={!!renameBotFor} title="Rename bot" width="max-w-sm" onclose={() => (renameBotFor = null)}>
	<form onsubmit={(e) => { e.preventDefault(); if (renameBotFor) void saveBotName(renameBotFor, renameBotName.trim()); }} novalidate>
		<Input label="Name" bind:value={renameBotName} required autocomplete="off" />
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Save</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (renameBotFor = null)}>Cancel</Button>
		<Button variant="primary" onclick={() => renameBotFor && saveBotName(renameBotFor, renameBotName.trim())}>Save</Button>
	{/snippet}
</Modal>

<NewBotDialog bind:open={newBotOpen} folderId={newBotFolder} projectId={newBotProject} />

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

<Modal open={!!deleteBotFor} title="Delete {deleteBotFor?.name ?? 'bot'}?" width="max-w-sm" onclose={() => (deleteBotFor = null)}>
	<p class="text-sm text-muted" data-testid="bot-delete-text">
		{deleteBotFor?.name} leaves your sidebar and stops working: its routines and chat apps stop using it. Its chats stay saved, and you can restore it from Settings › Bots.
	</p>
	{#if deleteBotFor?.is_default}
		<fieldset class="mt-3" data-testid="bot-delete-successor">
			<legend class="mb-1 text-sm font-medium text-fg">Which bot becomes your main bot?</legend>
			{#each successors as x (x.id)}
				<label class="flex cursor-pointer items-center gap-2 py-1 text-sm text-fg">
					<input type="radio" name="new-main-bot" value={x.id} bind:group={successorId} />
					<span class="truncate">{x.name}</span>
				</label>
			{/each}
		</fieldset>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (deleteBotFor = null)}>Cancel</Button>
		<Button variant="danger" loading={deleteBotBusy} disabled={!!deleteBotFor?.is_default && !successorId} onclick={confirmDeleteBot}>Delete bot</Button>
	{/snippet}
</Modal>

<Modal open={!!deleteChatFor} title="Delete this chat?" width="max-w-sm" onclose={() => (deleteChatFor = null)}>
	<p class="text-sm text-muted" data-testid="chat-delete-text">
		“{plainPreview(deleteChatFor?.title) || 'New chat'}” and its messages are deleted for good. The bot and its memory stay.
	</p>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (deleteChatFor = null)}>Cancel</Button>
		<Button variant="danger" loading={deleteChatBusy} onclick={confirmDeleteChat}>Delete chat</Button>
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

<Modal open={projectOpen} title="New project" width="max-w-sm" onclose={() => (projectOpen = false)}>
	<form onsubmit={createProject} novalidate>
		<Input label="Name" bind:value={projectName} required autocomplete="off" placeholder="Website" error={projectErr || undefined} />
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Create project</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (projectOpen = false)}>Cancel</Button>
		<Button variant="primary" loading={projectBusy} onclick={() => createProject()}>Create project</Button>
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
