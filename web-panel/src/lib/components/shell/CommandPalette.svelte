<script lang="ts">
	// Ctrl/Cmd+K command palette (bots, channels, chats, actions) and the app-wide shortcuts.
	// Mounted once in the (app) layout. It owns the New bot / New channel dialogs it opens, so the
	// sidebar needs no changes.
	import { tick } from 'svelte';
	import { fade } from 'svelte/transition';
	import { goto } from '$app/navigation';
	import { app } from '$lib/state/app.svelte';
	import { bots, botHref, botLook, threadHref } from '$lib/state/bots.svelte';
	import { channels } from '$lib/state/channels.svelte';
	import { channelHref } from '$lib/channels/rows';
	import { sidebarRail } from '$lib/state/sidebarRail.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { openSettings } from '$lib/state/settings.svelte';
	import { isTypingTarget, matchShortcut, worksWhileTyping, botOrder, adjacentBot, SHORTCUT_ROWS } from '$lib/state/shortcuts';
	import { GROUP_LABEL, rankItems, stepIndex, type PaletteGroup, type PaletteItem } from '$lib/util/paletteRank';
	import { dur, portal, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';
	import { ms } from '$lib/util/time';
	import { deepLink } from '$lib/state/deeplink.svelte';
	import { api } from '$lib/api';
	import { ApiError } from '$lib/api/client';
	import type { MessageHit } from '$lib/api/types';
	import { highlightParts, MESSAGE_SEARCH_DEBOUNCE_MS, MIN_MESSAGE_QUERY } from '$lib/util/messageSearch';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import NewBotDialog from '$lib/components/bots/NewBotDialog.svelte';
	import NewChannelModal from '$lib/components/channels/NewChannelModal.svelte';
	import Icon, { type IconName } from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';

	const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform);
	const modKey = isMac ? 'Cmd' : 'Ctrl';

	let open = $state(false);
	let helpOpen = $state(false);
	let newBotOpen = $state(false);
	let newChannelOpen = $state(false);
	let query = $state('');
	let active = $state(0);
	let root = $state<HTMLDivElement | null>(null);
	let panel = $state<HTMLDivElement | null>(null);
	let input = $state<HTMLInputElement | null>(null);
	let list = $state<HTMLDivElement | null>(null);
	let opener: HTMLElement | null = null;

	const uid = `cp${Math.random().toString(36).slice(2, 8)}`;
	const optId = (i: number) => `${uid}-o${i}`;

	// ---- what can be found ----
	interface Row extends PaletteItem {
		icon?: IconName;
		botId?: string;
		hit?: MessageHit;
		run: () => void;
	}

	function newChatWithCurrent() {
		const b = bots.current;
		if (!b) {
			openNewBot();
			return;
		}
		void goto(`${botHref(b)}/new`).then(() => window.dispatchEvent(new CustomEvent('synus:new-chat')));
	}
	function openNewBot() {
		void later(() => (newBotOpen = true));
	}
	function openNewChannel() {
		void later(() => (newChannelOpen = true));
	}
	/** let the palette hand focus back first, so the dialog remembers the right opener */
	async function later(f: () => void) {
		await tick();
		setTimeout(f, 0);
	}

	const rows = $derived.by<Row[]>(() => {
		const out: Row[] = [];
		const act = (id: string, label: string, icon: IconName, run: () => void, hint?: string, keywords?: string): Row => ({
			id: `a:${id}`, group: 'action', label, icon, run, hint, keywords, order: out.length
		});
		out.push(
			act('chat', bots.current ? `New chat with ${bots.current.name}` : 'New chat', 'compose', newChatWithCurrent, `${modKey}+N or Alt+N`, 'thread conversation'),
			act('bot', 'New bot', 'bot', openNewBot, undefined, 'create add assistant'),
			act('channel', 'New channel', 'users', openNewChannel, `${modKey}+Shift+N or Alt+Shift+N`, 'group create add'),
			act('settings', 'Settings', 'sliders', () => openSettings('general'), `${modKey}+,`, 'preferences account'),
			act('connectors', 'Connectors', 'plug', () => openSettings('connectors'), undefined, 'apps plugins integrations'),
			act('theme', theme.value === 'dark' ? 'Switch to light theme' : 'Switch to dark theme', theme.value === 'dark' ? 'sun' : 'moon', () => theme.toggle(), undefined, 'toggle theme appearance dark light mode'),
			act('rail', sidebarRail.on ? 'Expand sidebar' : 'Collapse sidebar', 'menu', () => sidebarRail.set(!sidebarRail.on), `${modKey}+B`, 'toggle rail'),
			act('help', 'Keyboard shortcuts', 'key', () => void later(() => (helpOpen = true)), '?', 'keys help hotkeys')
		);
		bots.visible.forEach((b, i) =>
			out.push({
				id: `b:${b.id}`, group: 'bot', label: b.name, hint: b.label || undefined, keywords: b.label, order: i,
				botId: b.id, run: () => void goto(botHref(b))
			})
		);
		bots.hidden.forEach((b, i) =>
			out.push({
				id: `b:${b.id}`, group: 'bot', label: b.name, hint: 'Hidden', keywords: b.label, order: 1000 + i,
				botId: b.id, run: () => void goto(botHref(b))
			})
		);
		channels.list.forEach((c, i) =>
			out.push({
				id: `c:${c.id}`, group: 'channel', label: c.name, hint: c.last_preview || undefined, icon: 'users', order: i,
				run: () => void goto(channelHref(c.id))
			})
		);
		const threads = app.threads
			.filter((t) => t.kind !== 'routine' && t.kind !== 'channel' && t.kind !== 'dm')
			.sort((a, b) => ms(b.updated_at) - ms(a.updated_at));
		threads.forEach((t, i) => {
			const b = bots.botOf(t);
			out.push({
				id: `t:${t.id}`, group: 'chat', label: t.title || 'Untitled chat', hint: b?.name, keywords: t.last_preview,
				icon: 'chat', order: i, botId: b?.id,
				run: () => void goto(b ? threadHref(b.id, t.id) : `/chat/${encodeURIComponent(t.id)}`)
			});
		});
		return out;
	});

	// ---- message search (hub, debounced) ----
	// messagesMode (Ctrl+Shift+F): only messages are listed
	let messagesMode = $state(false);
	let hits = $state<MessageHit[]>([]);
	let searching = $state(false);
	let searchFailed = $state(false);
	let searchBusy = $state(false);
	let seq = 0;
	/** the query `hits` answer; while the box says something else the old hits are stale and hidden */
	let hitsFor = $state('');

	function openHit(h: MessageHit) {
		const b = bots.byId(h.bot_id);
		const base =
			h.thread_kind === 'channel' ? channelHref(h.thread_id)
			: b ? threadHref(b.id, h.thread_id, h.thread_kind === 'dm')
			: `/chat/${encodeURIComponent(h.thread_id)}`;
		const anchor = `m-${h.message_id}`;
		void goto(`${base}#${anchor}`).then(async () => {
			// the hash does not change when the same hit is opened twice: the nonce makes the bubble
			// scroll to itself and highlight again (also covers a bubble that mounts a moment later)
			deepLink.jump(anchor);
			await tick();
			document.getElementById(anchor)?.scrollIntoView?.({ block: 'center' });
		});
	}
	const messageRows = $derived<Row[]>(
		(hitsFor === query.trim() ? hits : []).map((h, i) => ({
			id: `m:${h.message_id}`, group: 'message' as const, label: h.thread_title || 'Untitled chat',
			hint: bots.byId(h.bot_id)?.name, icon: 'chat' as IconName, order: i, botId: h.bot_id || undefined, hit: h,
			run: () => openHit(h)
		}))
	);
	$effect(() => {
		const q = query.trim();
		if (!open || [...q].length < MIN_MESSAGE_QUERY) {
			seq++;
			hits = [];
			hitsFor = '';
			searching = false;
			searchFailed = false;
			searchBusy = false;
			return;
		}
		const mine = ++seq;
		searching = true;
		const t = setTimeout(() => {
			api.searchMessages(q)
				.then((r) => {
					if (mine !== seq) return;
					hits = r;
					hitsFor = q;
					searchFailed = false;
					searchBusy = false;
				})
				.catch((e) => {
					if (mine !== seq) return;
					hits = [];
					hitsFor = '';
					searchBusy = e instanceof ApiError && e.status === 429;
					searchFailed = !searchBusy;
				})
				.finally(() => {
					if (mine === seq) searching = false;
				});
		}, MESSAGE_SEARCH_DEBOUNCE_MS);
		return () => clearTimeout(t);
	});

	const results = $derived<Row[]>(
		messagesMode ? messageRows : [...(rankItems(rows, query) as Row[]), ...messageRows]
	);
	// consecutive rows of one group share a heading
	const groups = $derived.by(() => {
		const out: { group: PaletteGroup; items: { row: Row; index: number }[] }[] = [];
		results.forEach((row, index) => {
			const last = out[out.length - 1];
			if (last && last.group === row.group) last.items.push({ row, index });
			else out.push({ group: row.group, items: [{ row, index }] });
		});
		return out;
	});

	$effect(() => {
		query;
		active = 0;
	});
	$effect(() => {
		if (active >= results.length) active = Math.max(0, results.length - 1);
	});
	$effect(() => {
		if (!open || !list) return;
		list.querySelector<HTMLElement>(`#${optId(active)}`)?.scrollIntoView?.({ block: 'nearest' });
	});

	// ---- open / close with focus management ----
	function show(q = '', messages = false) {
		if (open) {
			messagesMode = messages;
			query = q;
			input?.focus();
			return;
		}
		opener = document.activeElement as HTMLElement | null;
		messagesMode = messages;
		query = q;
		active = 0;
		open = true;
	}
	function close() {
		open = false;
	}
	$effect(() => {
		if (!open || !root) return;
		const layer = root;
		registerModal(layer);
		queueMicrotask(() => input?.focus());
		return () => {
			unregisterModal(layer);
			const o = opener;
			opener = null;
			// a navigation may have replaced the opener; fall back to the page body
			if (o && o.isConnected) o.focus?.();
		};
	});

	function choose(i: number) {
		const r = results[i];
		if (!r) return;
		close();
		r.run();
	}

	function onInputKey(e: KeyboardEvent) {
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			active = stepIndex(active, results.length, e.key === 'ArrowDown' ? 1 : -1);
		} else if (e.key === 'Home' && results.length && !query) {
			e.preventDefault();
			active = 0;
		} else if (e.key === 'End' && results.length && !query) {
			e.preventDefault();
			active = results.length - 1;
		} else if (e.key === 'Backspace' && messagesMode && !query) {
			e.preventDefault();
			messagesMode = false;
		} else if (e.key === 'Enter') {
			e.preventDefault();
			choose(active);
		}
	}
	function onPanelKey(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			close();
			return;
		}
		trapTab(e, panel);
	}

	// ---- app-wide shortcuts ----
	function jumpBot(n: number) {
		const b = botOrder(bots.visible)[n - 1];
		if (b) void goto(botHref(b));
	}
	function stepBot(dir: 1 | -1) {
		const ids = botOrder(bots.visible).map((b) => b.id);
		const id = adjacentBot(ids, bots.currentId, dir);
		if (id) void goto(botHref(id));
	}

	function onwindowkey(e: KeyboardEvent) {
		if (e.defaultPrevented || e.isComposing) return;
		const m = matchShortcut(e);
		if (!m) return;
		if (m.id === 'palette') {
			// works from inside fields and over other dialogs: the palette portals to <body> after them
			// and registerModal makes it the top of the modal stack (the rest goes inert, Tab is trapped,
			// Escape closes only it, and focus returns to the opener on close)
			e.preventDefault();
			if (open) close();
			else show();
			return;
		}
		if (open && m.id === 'search') {
			e.preventDefault();
			show(query, true);
			return;
		}
		if (open || helpOpen || newBotOpen || newChannelOpen) return;
		// only the bare "?" must not steal typing; on a Mac Option+letter/digit types characters, so
		// the Alt variants stay out of text fields there (Cmd works)
		if (isTypingTarget(e.target) && (!worksWhileTyping(m) || (m.alt && isMac))) return;
		// another dialog (Settings, a modal, the phone menu) is on screen
		if (document.querySelector('[aria-modal="true"]')) return;
		e.preventDefault();
		switch (m.id) {
			case 'new-chat':
				newChatWithCurrent();
				break;
			case 'new-channel':
				newChannelOpen = true;
				break;
			case 'bot-jump':
				jumpBot(m.n ?? 0);
				break;
			case 'bot-prev':
				stepBot(-1);
				break;
			case 'bot-next':
				stepBot(1);
				break;
			case 'toggle-rail':
				sidebarRail.set(!sidebarRail.on);
				break;
			case 'search':
				show('', true);
				break;
			case 'help':
				opener = document.activeElement as HTMLElement | null;
				helpOpen = true;
				break;
		}
	}
</script>

<svelte:window onkeydown={onwindowkey} />

{#if open}
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div
		bind:this={root}
		use:portal
		data-palette
		class="fixed inset-0 z-modal flex items-start justify-center px-3 pt-[12vh] sm:px-6"
		onkeydown={onPanelKey}
	>
		<button
			type="button"
			tabindex="-1"
			aria-label="Close command palette"
			class="absolute inset-0 cursor-default"
			style="background: var(--overlay)"
			onclick={close}
			transition:fade={{ duration: dur(120) }}
		></button>
		<div
			bind:this={panel}
			role="dialog"
			aria-modal="true"
			aria-label="Command palette"
			class="relative flex max-h-[min(30rem,76vh)] w-full max-w-xl flex-col overflow-hidden rounded-island border border-border bg-panel shadow-pop"
			transition:fade={{ duration: dur(120) }}
		>
			<div class="flex items-center gap-2 border-b border-border px-4">
				<Icon name="search" size={16} class="text-muted" />
				<input
					bind:this={input}
					bind:value={query}
					type="text"
					role="combobox"
					aria-label={messagesMode ? 'Search messages' : 'Search bots, channels, chats, actions and messages'}
					aria-expanded="true"
					aria-controls="{uid}-list"
					aria-autocomplete="list"
					aria-activedescendant={results.length ? optId(active) : undefined}
					autocomplete="off"
					autocapitalize="off"
					spellcheck="false"
					placeholder={messagesMode ? 'Search messages (Backspace for everything)' : 'Search bots, channels, chats, actions, messages'}
					class="h-12 min-w-0 flex-1 bg-transparent text-body text-fg outline-none placeholder:text-subtle coarse:h-14"
					onkeydown={onInputKey}
				/>
			</div>
			<div
				bind:this={list}
				id="{uid}-list"
				role="listbox"
				aria-label="Results"
				class="min-h-0 flex-1 overflow-y-auto p-2"
			>
				{#each groups as g (g.group)}
					<div role="group" aria-label={GROUP_LABEL[g.group]}>
						<div class="px-2 pb-1 pt-2 text-caption text-subtle" aria-hidden="true">{GROUP_LABEL[g.group]}</div>
						{#each g.items as { row, index } (row.id)}
							<!-- svelte-ignore a11y_click_events_have_key_events -->
							<div
								id={optId(index)}
								role="option"
								tabindex="-1"
								aria-selected={index === active}
								class="flex min-h-10 cursor-pointer items-center gap-3 rounded-md px-2 py-1.5 coarse:min-h-11 {index === active ? 'bg-hover text-fg' : 'text-muted'}"
								onmousemove={() => (active = index)}
								onmousedown={(e) => e.preventDefault()}
								onclick={() => choose(index)}
							>
								{#if row.group === 'bot' && row.botId}
									{@const b = bots.byId(row.botId)}
									{#if b}<BotAvatar look={botLook(b)} size={24} />{/if}
								{:else if row.icon}
									<Icon name={row.icon} size={16} />
								{/if}
								{#if row.hit}
									{@const h = row.hit}
									<span class="flex min-w-0 flex-1 flex-col">
										<span class="truncate text-caption text-subtle">{row.label}{row.hint ? ` · ${row.hint}` : ''}</span>
										<span class="line-clamp-2 break-words text-label text-muted" data-snippet>
											{#each highlightParts(h.snippet, h.matches) as p}{#if p.hit}<mark class="rounded-sm bg-accent/25 text-fg">{p.text}</mark>{:else}{p.text}{/if}{/each}
										</span>
									</span>
								{:else}
									<span class="min-w-0 flex-1 truncate text-label text-fg">{row.label}</span>
								{/if}
								{#if row.hint && !row.hit}
									<span class="max-w-[45%] shrink-0 truncate text-caption text-subtle">{row.hint}</span>
								{/if}
							</div>
						{/each}
					</div>
				{/each}
				{#if searchBusy && results.length}
					<p class="px-3 py-2 text-caption text-subtle">Search is busy, try again.</p>
				{/if}
				{#if searching && !results.length}
					<p class="px-3 py-8 text-center text-sm text-muted" role="status">Searching messages…</p>
				{:else if !results.length}
					<p class="px-3 py-8 text-center text-sm text-muted">
						{#if messagesMode && [...query.trim()].length < MIN_MESSAGE_QUERY}Type at least {MIN_MESSAGE_QUERY} letters to search messages.{:else if searchBusy}Search is busy, try again.{:else if searchFailed}Message search is unavailable right now.{:else}Nothing matches "{query.trim()}".{/if}
					</p>
				{/if}
			</div>
			<div class="flex items-center justify-between gap-3 border-t border-border px-4 py-2 text-caption text-subtle">
				<span>Up and Down to move, Enter to open, Esc to close</span>
				<button
					type="button"
					class="pressable rounded-md px-2 py-1 hover:bg-hover hover:text-fg coarse:min-h-11"
					onclick={() => { close(); void later(() => (helpOpen = true)); }}>Shortcuts</button
				>
			</div>
			<p class="sr-only" role="status" aria-live="polite" data-testid="palette-status">{#if messagesMode && !query.trim()}Searching messages only. Backspace goes back to everything. {/if}{#if !(searching && !results.length)}{results.length} {results.length === 1 ? 'result' : 'results'}{/if}</p>
		</div>
	</div>
{/if}

<Modal open={helpOpen} title="Keyboard shortcuts" width="max-w-md" onclose={() => (helpOpen = false)}>
	<dl class="divide-y divide-border">
		{#each SHORTCUT_ROWS as r (r.label)}
			<div class="flex min-h-10 items-center justify-between gap-4 py-2 coarse:min-h-11">
				<dt class="text-sm text-fg">{r.label}</dt>
				<dd class="flex shrink-0 items-center gap-1">
					{#each r.keys as k (k)}
						<kbd class="rounded border border-border bg-raised px-1.5 py-0.5 font-mono text-[11px] text-muted">{k === 'Mod' ? modKey : k}</kbd>
					{/each}
				</dd>
			</div>
		{/each}
	</dl>
</Modal>

<NewBotDialog bind:open={newBotOpen} />

<NewChannelModal
	open={newChannelOpen}
	onclose={() => (newChannelOpen = false)}
	oncreated={(c) => {
		newChannelOpen = false;
		channels.upsert(c);
		app.refreshThreadsSoon();
		void goto(channelHref(c.id));
	}}
/>
