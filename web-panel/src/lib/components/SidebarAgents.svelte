<script lang="ts">
	// The agent roster in the left sidebar, grouped as a tree:
	//   main agent (one per chat)        -> opens the chat's main conversation
	//     └ helper it started            -> opens a 1:1 view with that helper
	//         └ helper of a helper       (parent_id)
	// Shows the open chat's agents plus every chat that has agents still working, so a running
	// agent can never get lost in a long conversation. "Needs you" sorts first. Up to 6 helpers
	// per chat are visible; the rest sit behind "+N more" (helpers that need you, and the one on
	// screen, are always visible).
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { bots, botLook } from '$lib/state/bots.svelte';
	import { chatUrl } from '$lib/state/redirects';
	import BotAvatar from './bots/BotAvatar.svelte';
	import { live } from '$lib/state/live.svelte';
	import { missions } from '$lib/state/missions.svelte';
	import { sidebarSections } from '$lib/state/sidebar-sections.svelte';
	import Icon from './Icon.svelte';
	import VirtualList from './VirtualList.svelte';
	import AgentFace from './agents/AgentFace.svelte';
	import { isFinal, plainStatus } from './agents/meta';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	// the chat on screen: /b/<bot>/t/<id>, or the bot's main chat on /b/<bot>
	const openThread = $derived(
		page.params.id ?? (page.params.bot ? (bots.byId(page.params.bot)?.dm_thread_id ?? null) : null)
	);
	const urlOf = (threadId: string) => chatUrl(threadId, app.threads.find((t) => t.id === threadId), (t) => bots.botOf(t), bots.default);
	const botOfThread = (threadId: string) => bots.botOf(app.threads.find((t) => t.id === threadId));

	type Node = { agent: SubAgent; depth: number };
	type Group = { threadId: string; title: string; nodes: Node[]; working: number; needs: number; mainRunning: boolean; mainWaiting: boolean; total: number };

	const RANK: Record<SubAgent['status'], number> = { waiting: 0, running: 1, paused: 2, queued: 3, failed: 4, done: 5, stopped: 6 };
	const MAX_SHOWN = 6;

	// parents before children, siblings by what needs attention
	function tree(list: SubAgent[]): Node[] {
		const ids = new Set(list.map((a) => a.id));
		const kids = new Map<string | null, SubAgent[]>();
		for (const a of list) {
			const p = a.parent_id && ids.has(a.parent_id) ? a.parent_id : null;
			(kids.get(p) ?? kids.set(p, []).get(p)!).push(a);
		}
		const out: Node[] = [];
		const walk = (p: string | null, depth: number) => {
			const items = [...(kids.get(p) ?? [])].sort((x, y) => RANK[x.status] - RANK[y.status]);
			for (const a of items) {
				out.push({ agent: a, depth });
				if (depth < 3) walk(a.id, depth + 1);
			}
		};
		walk(null, 0);
		return out;
	}

	const groups = $derived.by(() => {
		const byThread = new Map<string, SubAgent[]>();
		for (const { taskId, threadId } of agents.allTasks()) {
			const list = agents.list(taskId);
			(byThread.get(threadId) ?? byThread.set(threadId, []).get(threadId)!).push(...list);
		}
		// one pass over the tasks, not one per chat
		const tasksOf = new Map<string, { status: string }[]>();
		for (const t of Object.values(live.tasks)) (tasksOf.get(t.thread_id) ?? tasksOf.set(t.thread_id, []).get(t.thread_id)!).push(t);
		const titles = new Map(app.threads.map((t) => [t.id, t.title]));
		const out: Group[] = [];
		for (const [threadId, list] of byThread) {
			const working = list.filter((a) => !isFinal(a.status)).length;
			// a finished chat stays only while it is the one on screen
			if (!working && threadId !== openThread) continue;
			const tasks = tasksOf.get(threadId) ?? [];
			out.push({
				threadId,
				title: titles.get(threadId) || 'Chat',
				nodes: tree(list),
				working,
				needs: list.filter((a) => a.status === 'waiting').length,
				mainRunning: tasks.some((t) => t.status === 'running' || t.status === 'queued'),
				mainWaiting: tasks.some((t) => t.status === 'waiting'),
				total: list.length
			});
		}
		// open chat first, then chats that need you, then the rest
		return out.sort((a, b) => Number(b.threadId === openThread) - Number(a.threadId === openThread) || b.needs - a.needs);
	});

	// folding: a chat's helpers fold under it; open by default
	let folded = $state<Record<string, boolean>>({});
	// long lists: the first few helpers, the rest behind "+N more"
	let expanded = $state<Record<string, boolean>>({});

	const isActive = (a: SubAgent) => agentsPanel.main && agentsPanel.selectedId === a.id && agentsPanel.taskId === a.task_id;

	function visible(g: Group): { shown: Node[]; hidden: number } {
		if (expanded[g.threadId] || g.nodes.length <= MAX_SHOWN) return { shown: g.nodes, hidden: 0 };
		const shown: Node[] = [];
		let hidden = 0;
		for (const n of g.nodes) {
			if (shown.length < MAX_SHOWN || n.agent.status === 'waiting' || isActive(n.agent)) shown.push(n);
			else hidden++;
		}
		return { shown, hidden };
	}

	async function openMain(threadId: string) {
		agentsPanel.leave();
		onnavigate?.();
		if (openThread !== threadId) await goto(urlOf(threadId));
	}
	async function openAgent(threadId: string, a: SubAgent) {
		agentsPanel.markSeen(a);
		onnavigate?.();
		if (openThread !== threadId) await goto(urlOf(threadId));
		agentsPanel.talk(a.task_id, a.id);
	}
	// once on screen, the agent's newest state counts as seen
	$effect(() => {
		if (!agentsPanel.main || !agentsPanel.taskId || !agentsPanel.selectedId) return;
		const a = agents.get(agentsPanel.taskId, agentsPanel.selectedId);
		if (a) agentsPanel.markSeen(a);
	});

	function mainLine(g: Group): string {
		if (g.needs) return `${g.needs} ${g.needs === 1 ? 'helper needs' : 'helpers need'} you`;
		const m = missions.get(g.threadId);
		if (m?.state === 'blocked') return 'Needs you';
		if (g.working) return `${g.working} ${g.working === 1 ? 'helper' : 'helpers'} working`;
		if (m?.state === 'active') return m.cycle > 0 ? `Working · cycle ${m.cycle}` : 'Working';
		return `${g.total} ${g.total === 1 ? 'helper' : 'helpers'} finished`;
	}

	function tone(a: SubAgent): string {
		if (a.status === 'waiting') return 'text-waiting';
		if (a.status === 'failed') return 'text-danger';
		if (a.status === 'running') return 'shimmer';
		return 'text-subtle';
	}

	const sectionOpen = $derived(sidebarSections.isOpen('agents'));
	const totalWorking = $derived(groups.reduce((n, g) => n + g.working, 0));

	// past VIRTUAL_AT rows (hundreds of helpers expanded) the tree renders as one flat list of
	// fixed-height rows and only the visible ones are in the DOM
	const VIRTUAL_AT = 40;
	const ROW_H = 32;
	type Row =
		| { type: 'main'; key: string; g: Group }
		| { type: 'agent'; key: string; g: Group; n: Node }
		| { type: 'more'; key: string; g: Group; hidden: number }
		| { type: 'less'; key: string; g: Group };
	const flatRows = $derived.by(() => {
		const out: Row[] = [];
		for (const g of groups) {
			out.push({ type: 'main', key: `m:${g.threadId}`, g });
			if (folded[g.threadId] || !g.nodes.length) continue;
			const v = visible(g);
			for (const n of v.shown) out.push({ type: 'agent', key: `a:${n.agent.task_id}/${n.agent.id}`, g, n });
			if (v.hidden) out.push({ type: 'more', key: `x:${g.threadId}`, g, hidden: v.hidden });
			else if (expanded[g.threadId] && g.nodes.length > MAX_SHOWN) out.push({ type: 'less', key: `l:${g.threadId}`, g });
		}
		return out;
	});
	const virtual = $derived(flatRows.length > VIRTUAL_AT);
</script>

{#snippet mainRow(g: Group)}
	{@const isOpenFold = !folded[g.threadId]}
	{@const onMain = openThread === g.threadId && !agentsPanel.main}
	{@const needsMain = g.needs > 0 || g.mainWaiting || missions.get(g.threadId)?.state === 'blocked'}
	<div class="sba-row group flex items-center rounded-md {onMain ? 'is-on' : ''}">
		<button type="button" class="pressable flex min-w-0 flex-1 items-center gap-2 py-1 pl-1.5 pr-1 text-left" onclick={() => openMain(g.threadId)} data-testid="sidebar-agent-main">
			<span class="relative grid shrink-0 place-items-center" style="width:24px;height:24px">
				<BotAvatar look={botLook(botOfThread(g.threadId))} size={22} />
				{#if g.mainWaiting}
					<span class="sba-wait absolute -inset-[2px] rounded-full border-[1.5px]" aria-hidden="true"></span>
				{:else if g.mainRunning}
					<span class="sba-spin absolute -inset-[2px] rounded-full border-[1.5px] border-transparent" aria-hidden="true"></span>
				{/if}
			</span>
			<span class="min-w-0 flex-1 leading-tight">
				<span class="block truncate text-[13px] text-fg">{botOfThread(g.threadId)?.name ?? app.agentName} <span class="text-subtle">· {g.title}</span></span>
				<span class="block truncate text-micro {needsMain ? 'text-waiting' : 'text-subtle'}">{mainLine(g)}</span>
			</span>
		</button>
		<button
			type="button"
			aria-expanded={isOpenFold}
			class="pressable mr-0.5 grid h-6 w-6 shrink-0 place-items-center rounded text-subtle hover:text-fg"
			aria-label={isOpenFold ? `Hide helpers of ${g.title}` : `Show helpers of ${g.title}`}
			onclick={() => (folded = { ...folded, [g.threadId]: isOpenFold })}
		>
			<Icon name="chevron-right" size={12} class="transition-transform {isOpenFold ? 'rotate-90' : ''}" />
		</button>
	</div>
{/snippet}

{#snippet agentRow(g: Group, n: Node, tag: 'li' | 'div')}
	{@const a = n.agent}
	{@const active = isActive(a)}
	{@const news = agentsPanel.isNews(a) && !active}
	<svelte:element this={tag} style="padding-left:{n.depth * 12}px" data-testid="sidebar-agent" data-status={a.status}>
		<button
			type="button"
			class="sba-row pressable flex h-7 w-full items-center gap-2 rounded-md px-1.5 text-left {active ? 'is-on' : ''}"
			onclick={() => openAgent(g.threadId, a)}
			aria-current={active ? 'true' : undefined}
			title={a.goal || a.name}
		>
			<AgentFace id={a.id} name={a.name} status={a.status} size={n.depth ? 16 : 18} />
			<span class="min-w-0 flex-1 truncate text-[13px] leading-tight">
				<span class={news ? 'font-semibold text-fg' : 'text-fg-2'}>{a.name}</span>
				<span class="text-micro {tone(a)}">· {plainStatus(a)}</span>
			</span>
			{#if news}<span class="h-1.5 w-1.5 shrink-0 rounded-full {a.status === 'waiting' ? 'bg-waiting' : 'bg-accent'}"><span class="sr-only">New</span></span>{/if}
		</button>
	</svelte:element>
{/snippet}

{#snippet moreBtn(g: Group, hidden: number)}
	<button type="button" class="pressable h-6 w-full rounded-md px-1.5 text-left text-micro text-subtle hover:text-fg" onclick={() => (expanded = { ...expanded, [g.threadId]: true })}>+{hidden} more</button>
{/snippet}

{#snippet lessBtn(g: Group)}
	<button type="button" class="pressable h-6 w-full rounded-md px-1.5 text-left text-micro text-subtle hover:text-fg" onclick={() => (expanded = { ...expanded, [g.threadId]: false })}>Show less</button>
{/snippet}

{#if groups.length}
	<section class="sba mt-2 border-t border-border px-2 pt-2" aria-labelledby="sb-agents" data-testid="sidebar-agents">
		<h2 class="eyebrow pb-1" id="sb-agents">
			<button
				type="button"
				class="pressable flex w-full items-center justify-between rounded-md px-2.5 py-0.5 text-left hover:text-fg"
				style="font:inherit;letter-spacing:inherit;text-transform:inherit"
				aria-expanded={sectionOpen}
				aria-controls="sb-agents-body"
				data-testid="sidebar-agents-toggle"
				onclick={() => sidebarSections.toggle('agents')}
			>
				<span class="flex items-center gap-1.5">
					<Icon name="chevron-right" size={10} class="shrink-0 transition-transform {sectionOpen ? 'rotate-90' : ''}" />
					Agents
				</span>
				{#if totalWorking}<span class="inline-flex items-center gap-1 text-micro normal-case tracking-normal text-subtle"><span class="h-1.5 w-1.5 rounded-full bg-running" style="animation: pulse-dot 1.4s infinite"></span>{totalWorking} working</span>{/if}
			</button>
		</h2>
		<div id="sb-agents-body" hidden={!sectionOpen}>
		{#if !sectionOpen}
			<!-- collapsed -->
		{:else if virtual}
			<div class="h-[42vh]" data-testid="sidebar-agents-virtual">
				<VirtualList items={flatRows} itemHeight={ROW_H} overscan={10} key={(r) => r.key} label="Agents by chat" chain>
					{#snippet children(r: Row)}
						<div style="height:{ROW_H}px" class="overflow-hidden">
							{#if r.type === 'main'}
								<div data-testid="sidebar-agent-group">
									{@render mainRow(r.g)}
								</div>
							{:else if r.type === 'agent'}
								<div class="ml-[13px] border-l border-[color:var(--border-strong)] pl-2">{@render agentRow(r.g, r.n, 'div')}</div>
							{:else if r.type === 'more'}
								<div class="ml-[13px] border-l border-[color:var(--border-strong)] pl-2">{@render moreBtn(r.g, r.hidden)}</div>
							{:else}
								<div class="ml-[13px] border-l border-[color:var(--border-strong)] pl-2">{@render lessBtn(r.g)}</div>
							{/if}
						</div>
					{/snippet}
				</VirtualList>
			</div>
		{:else}
			<ul class="space-y-px" aria-label="Agents by chat">
				{#each groups as g (g.threadId)}
					{@const isOpenFold = !folded[g.threadId]}
					{@const v = visible(g)}
					<li data-testid="sidebar-agent-group">
						<!-- main agent of this chat -->
						{@render mainRow(g)}

						<!-- its helpers, nested on a hairline -->
						{#if isOpenFold && g.nodes.length}
							<ul class="sba-tree relative ml-[13px] pl-2">
								{#each v.shown as n (n.agent.task_id + '/' + n.agent.id)}
									{@render agentRow(g, n, 'li')}
								{/each}
								{#if v.hidden}
									<li>{@render moreBtn(g, v.hidden)}</li>
								{:else if expanded[g.threadId] && g.nodes.length > MAX_SHOWN}
									<li>{@render lessBtn(g)}</li>
								{/if}
							</ul>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
		</div>
	</section>
{/if}

<style>
	/* row states come from tokens.css (--row-hover / --row-on): faint wash, no heavy fills */
	.sba-row:hover {
		background: var(--row-hover);
	}
	.sba-row.is-on {
		background: var(--row-on);
	}
	/* the hairline the helpers hang from */
	.sba-tree::before {
		content: '';
		position: absolute;
		left: 0;
		top: 2px;
		bottom: 6px;
		width: 1px;
		background: var(--border-strong);
	}
	.sba-spin {
		border-top-color: var(--st-running);
		border-right-color: color-mix(in srgb, var(--st-running) 35%, transparent);
		animation: sba-spin 1.1s linear infinite;
	}
	.sba-wait {
		border-color: var(--st-waiting);
		animation: pulse-dot 1.4s infinite;
	}
	@keyframes sba-spin {
		to {
			transform: rotate(360deg);
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.sba-spin,
		.sba-wait {
			animation: none;
		}
	}
</style>
