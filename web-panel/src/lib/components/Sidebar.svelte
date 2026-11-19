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
	import ThreadListItem from './ThreadListItem.svelte';
	import ConfirmModal from './ConfirmModal.svelte';
	import SidebarAgents from './SidebarAgents.svelte';
	import type { SectionId } from './settings/registry';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	const path = $derived(page.url.pathname);
	const nav = $derived<{ href: string; label: string; icon: IconName; section?: SectionId }[]>([
		{ href: '/projects', label: 'Projects', icon: 'folder' },
		{ href: '/activity', label: 'Activity', icon: 'activity' },
		{ href: '/scheduled', label: 'Scheduled', icon: 'clock' },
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

<div class="flex h-full w-full flex-col bg-sidebar">
	<div class="flex h-14 shrink-0 items-center justify-between px-4">
		<a href="/chat" class="flex items-center" onclick={onnavigate} aria-label="Synus home">
			<Logo size={22} />
		</a>
	</div>

	<div class="px-3">
		<a
			href="/chat"
			class="pressable flex h-10 items-center gap-2.5 rounded-md border border-border px-3 text-label hover:bg-hover"
			onclick={onnavigate}
		>
			<Icon name="compose" size={16} class="text-muted" />
			<span class="flex-1">New chat</span>
			<kbd class="font-mono text-[11px] text-subtle" style="letter-spacing:0">{isMac ? '⌘' : 'Ctrl'} K</kbd>
		</a>
	</div>

	<nav class="mt-3 space-y-0.5 px-3" aria-label="Main">
		{#each nav as n (n.href)}
			{@const active = n.section ? settings.open && settings.section === n.section : path.startsWith(n.href)}
			<a
				href={n.href}
				onclick={n.section ? (e) => { e.preventDefault(); openSection(n.section); } : onnavigate}
				aria-current={active ? 'page' : undefined}
				class="pressable flex h-9 items-center gap-2.5 rounded-md px-3 text-label font-normal {active
					? 'bg-hover text-fg'
					: 'text-muted hover:bg-surface hover:text-fg'}"
			>
				<Icon name={n.icon} size={16} />
				<span class="flex-1">{n.label}</span>
				{#if n.href === '/activity' && app.waitingCount > 0}
					<span class="flex h-5 min-w-5 items-center justify-center rounded-full bg-waiting px-1.5 text-[11px] font-semibold text-[var(--on-waiting)]">{app.waitingCount}<span class="sr-only"> waiting for you</span></span>
				{/if}
			</a>
		{/each}
	</nav>

	<SidebarAgents {onnavigate} />

	<div class="mt-5 flex min-h-0 flex-1 flex-col">
		<h2 class="eyebrow px-6 pb-1.5">Chats</h2>
		<div class="min-h-0 flex-1 overflow-y-auto px-3 pb-3">
			{#each projectGroups as g (g.id)}
				{@const key = 'p:' + g.id}
				{@const open = isOpen(key, true, g.items)}
				<h3 class="pt-3 first:pt-0" data-testid="thread-group-project">
					<button type="button" class="pressable flex w-full items-center gap-1.5 rounded-md px-3 py-1 text-left text-xs font-normal text-subtle hover:text-fg" aria-expanded={open} onclick={() => toggleFold(key, true, g.items)}>
						<Icon name="chevron-right" size={11} class="shrink-0 transition-transform {open ? 'rotate-90' : ''}" />
						<Icon name="folder" size={11} /> <span class="flex-1 truncate">{g.name}</span>
						{#if !open}<span class="text-[11px]">{g.items.length}</span>{/if}
					</button>
				</h3>
				{#if open}
					{#each g.items as t (t.id)}
						<ThreadListItem
							thread={t}
							active={page.params.id === t.id}
							state={stateOf(t.id)}
							onnavigate={onnavigate}
							ondelete={() => (toDelete = t)}
						/>
					{/each}
				{/if}
			{/each}
			{#each groups as g (g.label)}
				{@const key = 'd:' + g.label}
				{@const def = g.label === 'Today'}
				{@const open = isOpen(key, def, g.items)}
				<h3 class="pt-3 first:pt-0" data-testid="thread-group">
					<button type="button" class="pressable flex w-full items-center gap-1.5 rounded-md px-3 py-1 text-left text-xs font-normal text-subtle hover:text-fg" aria-expanded={open} onclick={() => toggleFold(key, def, g.items)}>
						<Icon name="chevron-right" size={11} class="shrink-0 transition-transform {open ? 'rotate-90' : ''}" />
						<span class="flex-1">{g.label}</span>
						{#if !open}<span class="text-[11px]">{g.items.length}</span>{/if}
					</button>
				</h3>
				{#if open}
					{#each g.items as t (t.id)}
						<ThreadListItem
							thread={t}
							active={page.params.id === t.id}
							state={stateOf(t.id)}
							onnavigate={onnavigate}
							ondelete={() => (toDelete = t)}
						/>
					{/each}
				{/if}
			{/each}
			{#if app.threads.length === 0}
				<p class="px-3 py-2 text-sm text-subtle">Your conversations will appear here.</p>
			{/if}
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
		<div class="px-3 pb-2">
			<button
				type="button"
				data-testid="setup-chip"
				class="pressable flex h-9 w-full items-center gap-2 rounded-md border border-border px-3 text-sm text-muted hover:border-border-strong hover:bg-hover hover:text-fg"
				onclick={() => openSection(next?.section)}
			>
				<span class="h-1.5 w-1.5 rounded-full bg-accent"></span>
				<span class="flex-1 text-left">Finish setup</span>
				<span class="text-xs text-subtle">{setupDone}/{steps.length}</span>
			</button>
		</div>
	{/if}

	<div class="flex items-center gap-1 border-t border-border p-2">
		<button
			type="button"
			onclick={() => openSection('general')}
			class="pressable flex min-w-0 flex-1 items-center gap-2.5 rounded-md px-2 py-1.5 text-left hover:bg-surface"
		>
			<Avatar name={app.user?.name ?? ''} size={28} />
			<span class="min-w-0 flex-1">
				<span class="block truncate text-label">{app.user?.name}</span>
				<span class="flex items-center gap-1.5 text-xs text-subtle">
					<AgentAvatar avatar={app.agent.avatar} size={12} />
					<span class="truncate">{app.agentName}</span>
				</span>
			</span>
		</button>
		<button
			type="button"
			class="pressable flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
			aria-label={theme.value === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
			onclick={() => theme.toggle()}
		>
			<Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={16} />
		</button>
		<button
			type="button"
			onclick={() => openSection()}
			aria-label="Settings"
			aria-haspopup="dialog"
			data-testid="settings-open"
			class="pressable flex h-9 w-9 items-center justify-center rounded-full hover:bg-hover hover:text-fg {settingsActive ? 'bg-hover text-fg' : 'text-muted'}"
		>
			<Icon name="sliders" size={16} />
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
