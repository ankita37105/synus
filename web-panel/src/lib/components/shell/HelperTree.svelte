<script lang="ts">
	// The helpers of one bot (or project) in the sidebar: the ones still working, plus the ones that
	// hit a problem. Finished helpers are not listed (they stay in the chat's run history). A failed
	// helper has a × to clear it, and "Clear all failed" clears them all. Each row opens the helper's
	// live work view: /b/<bot>/live/<task>, with ?agent=<id> for a subagent of a task.
	import type { AgentStatus, SubAgent } from '$lib/api/types';
	import { agents } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { isHelperVisible } from '$lib/util/staleHelpers';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { helpers, type HelperRef } from '$lib/state/helpers.svelte';
	import Icon from '../Icon.svelte';
	import AgentFace from '../agents/AgentFace.svelte';
	import { plainStatus } from '../agents/meta';

	interface Props {
		botId?: string;
		projectId?: string;
		/** only helpers of chats outside any project (a project lists its own) */
		outsideProjects?: boolean;
		/** called when a row is opened (the mobile drawer closes) */
		onnavigate?: () => void;
	}
	let { botId, projectId, outsideProjects = false, onnavigate }: Props = $props();

	interface Row {
		a: SubAgent;
		ref: HelperRef;
		href: string;
	}

	const SHOWN: AgentStatus[] = ['waiting', 'running', 'paused', 'queued', 'failed'];
	const RANK = Object.fromEntries(SHOWN.map((s, i) => [s, i])) as Record<string, number>;

	const keyOf = (a: SubAgent) => (a.kind === 'task' ? a.id : `${a.task_id}/${a.id}`);

	const rows = $derived.by<Row[]>(() => {
		const def = bots.default?.id;
		const threads = new Map(
			app.threads
				.filter((t) => (!botId || (t.bot_id || def) === botId) && (!projectId || t.project_id === projectId) && (!outsideProjects || !t.project_id))
				.map((t) => [t.id, t])
		);
		const out: Row[] = [];
		for (const { taskId, threadId } of agents.allTasks()) {
			const th = threads.get(threadId);
			if (!th) continue;
			const bot = botId ?? bots.botOf(th)?.id ?? def ?? '';
			const st = live.tasks[taskId]?.status;
			const taskRunning = st === 'running' || st === 'queued' || st === 'waiting';
			for (const a of agents.list(taskId)) {
				if (!SHOWN.includes(a.status) || helpers.isDismissed(keyOf(a)) || !isHelperVisible(a, taskRunning)) continue;
				const href =
					a.kind === 'task'
						? `${botHref(bot)}/live/${encodeURIComponent(a.id)}`
						: `${botHref(bot)}/live/${encodeURIComponent(a.task_id)}?agent=${encodeURIComponent(a.id)}`;
				out.push({ a, href, ref: { key: keyOf(a), kind: a.kind === 'task' ? 'task' : 'agent', threadId } });
			}
		}
		return out.sort((x, y) => RANK[x.a.status]! - RANK[y.a.status]!);
	});

	const failed = $derived(rows.filter((r) => r.a.status === 'failed'));

	function tone(a: SubAgent): string {
		if (a.status === 'waiting') return 'text-waiting';
		if (a.status === 'failed') return 'text-danger';
		if (a.status === 'running') return 'shimmer';
		return 'text-subtle';
	}

	function onkey(e: KeyboardEvent, r: Row) {
		// Delete on a focused failed helper clears it, like the ×
		if ((e.key === 'Delete' || e.key === 'Backspace') && r.a.status === 'failed') {
			e.preventDefault();
			void helpers.dismiss(r.ref);
		}
	}
</script>

{#if rows.length}
	<section class="ht" aria-label="Helpers" data-testid="helper-tree">
		<ul class="space-y-px">
			{#each rows as r (r.ref.key)}
				{@const a = r.a}
				<li class="ht-row group flex items-center rounded-md" data-testid="helper-row" data-status={a.status}>
					<a
						href={r.href}
						class="ht-main pressable flex min-w-0 flex-1 items-center gap-2 rounded-md px-1.5 text-left"
						title={a.goal || a.name}
						onclick={() => onnavigate?.()}
						onkeydown={(e) => onkey(e, r)}
					>
						<AgentFace id={a.id} name={a.name} status={a.status} size={18} />
						<span class="min-w-0 flex-1 truncate text-[13px] leading-tight">
							<span class="text-fg-2">{a.name}</span>
							<span class="text-micro {tone(a)}">· {plainStatus(a)}</span>
						</span>
					</a>
					{#if a.status === 'failed'}
						<button
							type="button"
							class="ht-x pressable grid shrink-0 place-items-center rounded text-subtle hover:text-fg"
							aria-label="Dismiss {a.name}"
							title="Dismiss"
							data-testid="helper-dismiss"
							disabled={!!helpers.busy[r.ref.key]}
							onclick={() => helpers.dismiss(r.ref)}
						>
							<Icon name="x" size={12} />
						</button>
					{/if}
				</li>
			{/each}
		</ul>
		{#if failed.length}
			<button
				type="button"
				class="ht-clear pressable mt-0.5 w-full rounded-md px-1.5 text-left text-micro text-subtle hover:text-fg"
				data-testid="helper-clear-failed"
				onclick={() => helpers.clearFailed(failed.map((r) => r.ref))}
			>
				Clear all failed ({failed.length})
			</button>
		{/if}
	</section>
{/if}

<style>
	.ht-row:hover,
	.ht-row:focus-within {
		background: var(--row-hover);
	}
	.ht-main,
	.ht-x,
	.ht-clear {
		min-height: 28px;
	}
	.ht-x {
		width: 28px;
	}
	/* touch screens: 44px targets */
	@media (pointer: coarse) {
		.ht-main,
		.ht-x,
		.ht-clear {
			min-height: 44px;
		}
		.ht-x {
			min-width: 44px;
		}
	}
</style>
