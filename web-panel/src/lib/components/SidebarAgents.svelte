<script lang="ts">
	// The agent roster in the left sidebar, grouped as a tree:
	//   main agent (one per chat)        -> opens the chat's main conversation
	//     └ subagent it started          -> opens a 1:1 view with that subagent
	//         └ subagent of a subagent   (parent_id)
	// Shows the open chat's agents plus every chat that has agents still working, so a running
	// agent can never get lost in a long conversation. "Needs you" sorts first.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import AgentAvatar from './AgentAvatar.svelte';
	import Icon from './Icon.svelte';
	import AgentFace from './agents/AgentFace.svelte';
	import { isFinal, plainStatus } from './agents/meta';

	interface Props {
		onnavigate?: () => void;
	}
	let { onnavigate }: Props = $props();

	const openThread = $derived(page.params.id ?? null);

	type Node = { agent: SubAgent; depth: number };
	type Group = { threadId: string; title: string; nodes: Node[]; working: number; needs: number; mainRunning: boolean; total: number };

	const RANK: Record<SubAgent['status'], number> = { waiting: 0, running: 1, paused: 2, queued: 3, failed: 4, done: 5, stopped: 6 };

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
		const out: Group[] = [];
		for (const [threadId, list] of byThread) {
			const working = list.filter((a) => !isFinal(a.status)).length;
			// a finished chat stays only while it is the one on screen
			if (!working && threadId !== openThread) continue;
			const mainRunning = Object.values(live.tasks).some((t) => t.thread_id === threadId && (t.status === 'running' || t.status === 'queued' || t.status === 'waiting'));
			out.push({
				threadId,
				title: app.threads.find((t) => t.id === threadId)?.title || 'Chat',
				nodes: tree(list),
				working,
				needs: list.filter((a) => a.status === 'waiting').length,
				mainRunning,
				total: list.length
			});
		}
		// open chat first, then chats that need you, then the rest
		return out.sort((a, b) => Number(b.threadId === openThread) - Number(a.threadId === openThread) || b.needs - a.needs);
	});

	// folding: a chat's subagents fold under it; open by default
	let folded = $state<Record<string, boolean>>({});
	// long lists: show the first few finished agents, the rest behind "+N more"
	let expanded = $state<Record<string, boolean>>({});
	const MAX_DONE = 3;

	function visible(g: Group): { shown: Node[]; hidden: number } {
		if (expanded[g.threadId]) return { shown: g.nodes, hidden: 0 };
		let done = 0;
		const shown: Node[] = [];
		let hidden = 0;
		for (const n of g.nodes) {
			if (n.depth === 0 && isFinal(n.agent.status) && ++done > MAX_DONE) hidden++;
			else if (n.depth > 0 && isFinal(n.agent.status) && done > MAX_DONE) hidden++;
			else shown.push(n);
		}
		return { shown, hidden };
	}

	const isActive = (a: SubAgent) => agentsPanel.main && agentsPanel.selectedId === a.id && agentsPanel.taskId === a.task_id;

	async function openMain(threadId: string) {
		agentsPanel.leave();
		onnavigate?.();
		if (openThread !== threadId) await goto(`/chat/${threadId}`);
	}
	async function openAgent(threadId: string, a: SubAgent) {
		agentsPanel.markSeen(a);
		onnavigate?.();
		if (openThread !== threadId) await goto(`/chat/${threadId}`);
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
		if (g.working) return `${g.working} ${g.working === 1 ? 'helper' : 'helpers'} working`;
		return `${g.total} ${g.total === 1 ? 'helper' : 'helpers'} finished`;
	}
</script>

{#if groups.length}
	<section class="mt-4 px-3" aria-labelledby="sb-agents" data-testid="sidebar-agents">
		<h2 class="eyebrow flex items-center justify-between px-3 pb-1.5" id="sb-agents">
			<span>Agents</span>
			{#if groups.some((g) => g.working)}<span class="inline-flex items-center gap-1 text-[11px] normal-case tracking-normal text-subtle"><span class="h-1.5 w-1.5 rounded-full bg-accent" style="animation: pulse-dot 1.4s infinite"></span>{groups.reduce((n, g) => n + g.working, 0)} working</span>{/if}
		</h2>
		<ul class="max-h-[45vh] space-y-1 overflow-y-auto" role="tree" aria-label="Agents by chat">
			{#each groups as g (g.threadId)}
				{@const isOpenFold = !folded[g.threadId]}
				{@const onMain = openThread === g.threadId && !agentsPanel.main}
				{@const v = visible(g)}
				<li role="treeitem" aria-expanded={isOpenFold} aria-selected={onMain} data-testid="sidebar-agent-group">
					<!-- main agent of this chat -->
					<div class="group flex items-center rounded-lg {onMain ? 'bg-hover' : 'hover:bg-surface'}">
						<button type="button" class="pressable flex min-w-0 flex-1 items-center gap-2.5 px-2 py-1.5 text-left" onclick={() => openMain(g.threadId)} data-testid="sidebar-agent-main">
							<span class="relative shrink-0">
								<AgentAvatar avatar={app.agent.avatar} size={30} />
								{#if g.mainRunning}<span class="absolute -bottom-0.5 -right-0.5 h-2.5 w-2.5 rounded-full border-2 border-sidebar bg-accent" style="animation: pulse-dot 1.4s infinite"></span>{/if}
							</span>
							<span class="min-w-0 flex-1">
								<span class="block truncate text-sm font-medium text-fg">{app.agentName} <span class="font-normal text-subtle">· {g.title}</span></span>
								<span class="block truncate text-xs {g.needs ? 'text-waiting' : 'text-subtle'}">{mainLine(g)}</span>
							</span>
						</button>
						<button
							type="button"
							class="pressable mr-1 grid h-7 w-7 shrink-0 place-items-center rounded-md text-subtle hover:bg-hover hover:text-fg"
							aria-label={isOpenFold ? `Hide helpers of ${g.title}` : `Show helpers of ${g.title}`}
							onclick={() => (folded = { ...folded, [g.threadId]: isOpenFold })}
						>
							<Icon name="chevron-right" size={13} class="transition-transform {isOpenFold ? 'rotate-90' : ''}" />
						</button>
					</div>

					<!-- its subagents, nested -->
					{#if isOpenFold}
						<ul role="group" class="relative ml-[22px] border-l border-border pl-1.5">
							{#each v.shown as n (n.agent.task_id + '/' + n.agent.id)}
								{@const a = n.agent}
								{@const active = isActive(a)}
								{@const news = agentsPanel.isNews(a) && !active}
								<li role="treeitem" aria-selected={active} style="padding-left:{n.depth * 14}px" data-testid="sidebar-agent" data-status={a.status}>
									<button
										type="button"
										class="pressable flex w-full items-center gap-2.5 rounded-lg px-2 py-1.5 text-left {active ? 'bg-hover' : 'hover:bg-surface'}"
										onclick={() => openAgent(g.threadId, a)}
										title={a.goal || a.name}
									>
										<AgentFace id={a.id} name={a.name} status={a.status} size={n.depth ? 22 : 26} />
										<span class="min-w-0 flex-1">
											<span class="block truncate text-sm {news ? 'font-semibold text-fg' : 'text-fg'}">{a.name}</span>
											<span class="block truncate text-xs {a.status === 'waiting' ? 'text-waiting' : a.status === 'failed' ? 'text-danger' : a.status === 'running' ? 'shimmer' : 'text-subtle'}">{plainStatus(a)}</span>
										</span>
										{#if news}<span class="h-2 w-2 shrink-0 rounded-full bg-accent"><span class="sr-only">New</span></span>{/if}
									</button>
								</li>
							{/each}
							{#if v.hidden}
								<li><button type="button" class="pressable w-full rounded-md px-2 py-1 text-left text-xs text-subtle hover:text-fg" onclick={() => (expanded = { ...expanded, [g.threadId]: true })}>+ {v.hidden} more finished</button></li>
							{/if}
						</ul>
					{/if}
				</li>
			{/each}
		</ul>
	</section>
{/if}
