<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { openSettings, settings } from '$lib/state/settings.svelte';
	import { firstIncomplete, setupComplete, setupSteps } from '$lib/state/setup';
	import { toast } from '$lib/state/toast.svelte';
	import { dayBucket } from '$lib/util/time';
	import type { Thread } from '$lib/api/types';
	import Icon, { type IconName } from './Icon.svelte';
	import Avatar from './Avatar.svelte';
	import Logo from './Logo.svelte';
	import AgentAvatar from './AgentAvatar.svelte';
	import Dot from './Dot.svelte';
	import ConfirmModal from './ConfirmModal.svelte';
	import { unread } from '$lib/state/unread.svelte';
	import { missions } from '$lib/state/missions.svelte';
	import SidebarAgents from './SidebarAgents.svelte';
	import { sidebarSections } from '$lib/state/sidebar-sections.svelte';
	import type { SectionId } from './settings/registry';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	const path = $derived(page.url.pathname);
	const nav = $derived<{ href: string; label: string; icon: IconName; section?: SectionId }[]>([
		{ href: '/projects', label: 'Projects', icon: 'folder' },
		{ href: '/activity', label: 'Activity', icon: 'activity' },
		{ href: '/fleet', label: 'Fleet', icon: 'layers' },
		{ href: '/scheduled', label: 'Scheduled', icon: 'clock' },
		{ href: '/memory', label: 'Memory', icon: 'archive' },
		{ href: '/servers', label: 'Servers', icon: 'server' },
		{ href: '/settings/connectors', label: 'Connectors', icon: 'plug', section: 'connectors' },
		...(app.isAdmin ? [{ href: '/admin', label: 'Admin', icon: 'shield' as IconName }] : [])
	]);

	function stateOf(threadId: string): 'running' | 'waiting' | null {
		let st: 'running' | 'waiting' | null = null;
		for (const t of Object.values(live.tasks)) {
			if (t.thread_id !== threadId) continue;
			if (t.status === 'waiting') return 'waiting';
			if (t.status === 'running' || t.status === 'queued') st = 'running';
		}
		return st;
	}

	// unread badges: fetched once the account data is in (live events keep them current)
	let unreadLoaded = false;
	$effect(() => {
		if (!app.dataLoaded || unreadLoaded) return;
		unreadLoaded = true;
		void unread.load();
	});
	// after a dropped connection comes back, refetch the counts (events missed while away)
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
	function unreadOf(threadId: string): number {
		return threadId === page.params.id ? 0 : unread.count(threadId);
	}

	// a mission cycle running somewhere we have not loaded the mission for: fetch it once
	const MISSION_TITLE = /^Mission\b/;
	const asked = new Set<string>();
	$effect(() => {
		for (const t of Object.values(live.tasks)) {
			if (!t.thread_id || asked.has(t.thread_id) || t.thread_id in missions.byThread) continue;
			if (!MISSION_TITLE.test(t.title || '')) continue;
			asked.add(t.thread_id);
			void missions.load(t.thread_id);
		}
	});
	/** the small live line under a mission chat ("Working · cycle 7", "Needs you"), or null */
	function missionLine(threadId: string): { text: string; needs: boolean } | null {
		const m = missions.get(threadId);
		if (!m) return null;
		if (m.state === 'blocked') return { text: 'Needs you', needs: true };
		if (m.state !== 'active') return null;
		return { text: m.cycle > 0 ? `Working · cycle ${m.cycle}` : 'Working', needs: false };
	}

	// Chats that belong to a project are grouped under it (most recently used project first);
	// the rest are quick chats grouped by day.
	const projectGroups = $derived.by(() => {
		const out: { id: string; name: string; items: Thread[] }[] = [];
		for (const t of app.threads) {
			if (!t.project_id) continue;
			let g = out.find((x) => x.id === t.project_id);
			if (!g) {
				const name = app.projects.find((p) => p.id === t.project_id)?.name ?? 'Project';
				out.push((g = { id: t.project_id, name, items: [] }));
			}
			g.items.push(t);
		}
		return out;
	});
	const groups = $derived.by(() => {
		const out: { label: string; items: Thread[] }[] = [];
		for (const t of app.threads) {
			if (t.project_id) continue;
			const label = dayBucket(t.updated_at);
			let g = out.find((x) => x.label === label);
			if (!g) out.push((g = { label, items: [] }));
			g.items.push(t);
		}
		return out;
	});

	// Day/project groups fold. "Today" starts open, older days start folded; the user's choice is
	// remembered per label. The group holding the open chat is always shown.
	const FOLD_KEY = 'synus.sidebar.folds';
	let folds = $state<Record<string, boolean>>(
		(() => {
			try {
				return JSON.parse(localStorage.getItem(FOLD_KEY) ?? '{}');
			} catch {
				return {};
			}
		})()
	);
	function isOpen(key: string, defaultOpen: boolean, items: Thread[]): boolean {
		if (items.some((t) => t.id === page.params.id)) return true;
		return folds[key] ?? defaultOpen;
	}
	function toggleFold(key: string, defaultOpen: boolean, items: Thread[]) {
		folds = { ...folds, [key]: !isOpen(key, defaultOpen, items) };
		try {
			localStorage.setItem(FOLD_KEY, JSON.stringify(folds));
		} catch {
			/* ignore */
		}
	}

	let toDelete = $state<Thread | null>(null);
	async function remove() {
		const t = toDelete;
		if (!t) return;
		try {
			await api.deleteThread(t.id);
			app.threads = app.threads.filter((x) => x.id !== t.id);
			live.removeThread(t.id);
			toDelete = null;
			if (page.params.id === t.id) await goto('/chat');
		} catch (e) {
			toast.err(e);
		}
	}

	// first-run setup chip: "Finish setup 2/3" opens Settings on the first step still to do
	const steps = $derived(setupSteps(app.setup));
	const setupDone = $derived(steps.filter((s) => s.done).length);
	const showChip = $derived(app.dataLoaded && !prefs.setupDismissed && !setupComplete(steps));
	const settingsActive = $derived(settings.open);

	function openSection(section?: SectionId) {
		onnavigate?.();
		openSettings(section);
	}

	const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform);
</script>

{#snippet chatRow(t: Thread)}
	{@const active = page.params.id === t.id}
	{@const st = stateOf(t.id)}
	{@const ml = missionLine(t.id)}
	{@const n = unreadOf(t.id)}
	<div class="sb-row group relative flex items-center rounded-md {active ? 'is-on' : ''}" data-testid="thread-row">
		<a
			href="/chat/{t.id}"
			class="flex min-w-0 flex-1 items-center gap-2 py-[5px] pl-2.5 pr-8 text-[13px] leading-tight {active ? 'text-fg' : n ? 'text-fg' : 'text-muted group-hover:text-fg'}"
			aria-current={active ? 'page' : undefined}
			onclick={onnavigate}
		>
			{#if st || ml}
				<Dot state={ml?.needs || st === 'waiting' ? 'waiting' : 'running'} pulse={st === 'running' || (!!ml && !ml.needs)} size={6} />
			{/if}
			<span class="min-w-0 flex-1">
				<span class="block truncate {n ? 'font-medium' : 'font-normal'}">{t.title || 'New chat'}</span>
				{#if ml}
					<span class="mt-px block truncate text-[11px] {ml.needs ? 'text-waiting' : 'text-subtle'}" data-testid="thread-mission">{ml.text}</span>
				{/if}
			</span>
			{#if st === 'waiting' && !ml?.needs}<span class="sr-only">Waiting for you</span>{:else if st === 'running' && !ml}<span class="sr-only">Running</span>{/if}
		</a>
		{#if n > 0}
			<span
				class="pointer-events-none absolute right-2 grid h-4 min-w-4 place-items-center rounded-full bg-accent-soft px-1 text-[10px] font-semibold leading-none text-accent group-hover:opacity-0 group-focus-within:opacity-0 [@media(hover:none)]:right-8 [@media(hover:none)]:opacity-100"
				data-testid="thread-unread">{n > 9 ? '9+' : n}<span class="sr-only"> new {n === 1 ? 'result' : 'results'}</span></span
			>
		{/if}
		<button
			type="button"
			class="pressable absolute right-1 flex h-6 w-6 items-center justify-center rounded text-subtle opacity-0 hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100"
			aria-label="Delete chat: {t.title || 'New chat'}"
			onclick={() => (toDelete = t)}><Icon name="trash" size={13} /></button
		>
	</div>
{/snippet}

<div class="sb flex h-full w-full flex-col bg-sidebar">
	<div class="flex h-12 shrink-0 items-center justify-between px-4">
		<a href="/chat" class="flex items-center" onclick={onnavigate} aria-label="Synus home">
			<Logo size={20} />
		</a>
	</div>

	<div class="px-2">
		<a
			href="/chat"
			class="sb-row pressable flex h-8 items-center gap-2 rounded-md border border-border px-2.5 text-[13px] text-fg"
			onclick={onnavigate}
		>
			<Icon name="compose" size={15} class="text-muted" />
			<span class="flex-1">New chat</span>
			<kbd class="font-mono text-[10px] text-subtle" style="letter-spacing:0">{isMac ? '⌘' : 'Ctrl'} K</kbd>
		</a>
	</div>

	<!-- one scroll box for menu, agents and chats: the whole body scrolls with wheel/trackpad -->
	<div class="sb-body mt-2 min-h-0 flex-1 overflow-y-auto overscroll-auto" data-testid="sidebar-body">
	<h2 class="eyebrow px-2 pb-1">
		<button
			type="button"
			class="pressable flex w-full items-center gap-1.5 rounded-md px-2.5 py-0.5 text-left uppercase hover:text-fg"
			style="font:inherit;letter-spacing:inherit;text-transform:inherit"
			aria-expanded={sidebarSections.isOpen('menu')}
			aria-controls="sb-menu-body"
			data-testid="sidebar-menu-toggle"
			onclick={() => sidebarSections.toggle('menu')}
		>
			<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {sidebarSections.isOpen('menu') ? 'rotate-90' : ''}" />
			Menu
		</button>
	</h2>
	<nav id="sb-menu-body" class="space-y-px px-2" aria-label="Main" hidden={!sidebarSections.isOpen('menu')}>
		{#each nav as n (n.href)}
			{@const active = n.section ? settings.open && settings.section === n.section : path.startsWith(n.href)}
			<a
				href={n.href}
				onclick={n.section ? (e) => { e.preventDefault(); openSection(n.section); } : onnavigate}
				aria-current={active ? 'page' : undefined}
				class="sb-row pressable flex h-8 items-center gap-2 rounded-md px-2.5 text-[13px] font-normal {active
					? 'is-on text-fg'
					: 'text-muted hover:text-fg'}"
			>
				<Icon name={n.icon} size={15} />
				<span class="flex-1">{n.label}</span>
				{#if n.href === '/activity' && app.waitingCount > 0}
					<span class="flex h-4 min-w-4 items-center justify-center rounded-full bg-waiting px-1 text-[10px] font-semibold text-[var(--on-waiting)]">{app.waitingCount}<span class="sr-only"> waiting for you</span></span>
				{/if}
			</a>
		{/each}
	</nav>

	<SidebarAgents {onnavigate} />

	<div class="mt-2 flex flex-col border-t border-border pt-2">
		<h2 class="eyebrow flex items-center justify-between px-2 pb-1">
			<button
				type="button"
				class="pressable flex w-full items-center justify-between rounded-md px-2.5 py-0.5 text-left uppercase hover:text-fg"
				style="font:inherit;letter-spacing:inherit;text-transform:inherit"
				aria-expanded={sidebarSections.isOpen('chats')}
				aria-controls="sb-chats-body"
				data-testid="sidebar-chats-toggle"
				onclick={() => sidebarSections.toggle('chats')}
			>
				<span class="flex items-center gap-1.5">
					<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {sidebarSections.isOpen('chats') ? 'rotate-90' : ''}" />
					Chats
				</span>
				{#if unread.total > 0}<span class="text-[11px] normal-case tracking-normal text-accent">{unread.total} new</span>{/if}
			</button>
		</h2>
		<div id="sb-chats-body" class="px-2 pb-3" hidden={!sidebarSections.isOpen('chats')}>
			{#each projectGroups as g (g.id)}
				{@const key = 'p:' + g.id}
				{@const open = isOpen(key, true, g.items)}
				{@const fresh = g.items.reduce((s, t) => s + unreadOf(t.id), 0)}
				<h3 class="pt-2 first:pt-0" data-testid="thread-group-project">
					<button type="button" class="pressable flex w-full items-center gap-1.5 rounded-md px-2.5 py-0.5 text-left text-[11px] font-normal text-subtle hover:text-fg" aria-expanded={open} onclick={() => toggleFold(key, true, g.items)}>
						<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {open ? 'rotate-90' : ''}" />
						<Icon name="folder" size={11} /> <span class="flex-1 truncate">{g.name}</span>
						{#if !open}
							{#if fresh}<span class="h-1.5 w-1.5 rounded-full bg-accent"><span class="sr-only">New results</span></span>{/if}
							<span class="text-[11px]">{g.items.length}</span>
						{/if}
					</button>
				</h3>
				{#if open}
					{#each g.items as t (t.id)}
						{@render chatRow(t)}
					{/each}
				{/if}
			{/each}
			{#each groups as g (g.label)}
				{@const key = 'd:' + g.label}
				{@const def = g.label === 'Today'}
				{@const open = isOpen(key, def, g.items)}
				{@const fresh = g.items.reduce((s, t) => s + unreadOf(t.id), 0)}
				<h3 class="pt-2 first:pt-0" data-testid="thread-group">
					<button type="button" class="pressable flex w-full items-center gap-1.5 rounded-md px-2.5 py-0.5 text-left text-[11px] font-normal text-subtle hover:text-fg" aria-expanded={open} onclick={() => toggleFold(key, def, g.items)}>
						<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {open ? 'rotate-90' : ''}" />
						<span class="flex-1">{g.label}</span>
						{#if !open}
							{#if fresh}<span class="h-1.5 w-1.5 rounded-full bg-accent"><span class="sr-only">New results</span></span>{/if}
							<span class="text-[11px]">{g.items.length}</span>
						{/if}
					</button>
				</h3>
				{#if open}
					{#each g.items as t (t.id)}
						{@render chatRow(t)}
					{/each}
				{/if}
			{/each}
			{#if app.threads.length === 0}
				<p class="px-2.5 py-2 text-[13px] text-subtle">Your conversations will appear here.</p>
			{/if}
		</div>
	</div>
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
				class="sb-row pressable flex h-8 w-full items-center gap-2 rounded-md border border-border px-2.5 text-[13px] text-muted hover:border-border-strong hover:text-fg"
				onclick={() => openSection(next?.section)}
			>
				<span class="h-1.5 w-1.5 rounded-full bg-accent"></span>
				<span class="flex-1 text-left">Finish setup</span>
				<span class="text-xs text-subtle">{setupDone}/{steps.length}</span>
			</button>
		</div>
	{/if}

	<div class="flex items-center gap-0.5 border-t border-border p-1.5">
		<button
			type="button"
			onclick={() => openSection('general')}
			class="sb-row pressable flex min-w-0 flex-1 items-center gap-2 rounded-md px-1.5 py-1 text-left"
		>
			<Avatar name={app.user?.name ?? ''} size={26} />
			<span class="min-w-0 flex-1">
				<span class="block truncate text-[13px] text-fg">{app.user?.name}</span>
				<span class="flex items-center gap-1.5 text-[11px] text-subtle">
					<AgentAvatar avatar={app.agent.avatar} size={12} />
					<span class="truncate">{app.agentName}</span>
				</span>
			</span>
		</button>
		<button
			type="button"
			class="sb-row pressable flex h-8 w-8 items-center justify-center rounded-md text-muted hover:text-fg"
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
			class="sb-row pressable flex h-8 w-8 items-center justify-center rounded-md hover:text-fg {settingsActive ? 'is-on text-fg' : 'text-muted'}"
		>
			<Icon name="sliders" size={15} />
		</button>
	</div>
</div>

<ConfirmModal
	open={!!toDelete}
	title="Delete this chat?"
	body="The conversation is removed from Synus. Files the agent created on your server stay where they are."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (toDelete = null)}
/>

<style>
	/* sidebar tokens: rows wash faintly on hover and a touch more when selected (works in both
	   themes because it mixes the text colour); sections are split by hairlines, never fills */
	.sb {
		--sb-hover: color-mix(in srgb, var(--text) 4.5%, transparent);
		--sb-on: color-mix(in srgb, var(--text) 8%, transparent);
	}
	.sb :global(.sb-row:hover) {
		background: var(--sb-hover);
	}
	.sb :global(.sb-row.is-on) {
		background: var(--sb-on);
	}
</style>
