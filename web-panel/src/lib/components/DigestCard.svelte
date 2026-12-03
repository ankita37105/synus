<script module lang="ts">
	import type { DigestItem } from '$lib/api/types';

	/** a task title without the "[Attached file: …]" markers a message carries (also a cut-off one) */
	export function cleanTitle(t: string | undefined): string {
		return (t ?? '').replace(/\s*\[Attached file:[^\]]*(\]|$)/g, '').trim();
	}

	/** one calm line for a finished task: its first real sentence, plain text, short */
	export function digestLine(summary: string | undefined, max = 180): string {
		if (!summary) return '';
		let inCode = false;
		for (const raw of summary.split('\n')) {
			const line = raw.trim();
			if (line.startsWith('```')) {
				inCode = !inCode;
				continue;
			}
			if (inCode || !line) continue;
			const t = line
				.replace(/^#{1,6}\s+/, '')
				.replace(/^(?:[-*•+]|\d{1,2}[.)])\s+/, '')
				.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
				.replace(/\*\*|__|`/g, '')
				.trim();
			if (!t) continue;
			return t.length > max ? `${t.slice(0, max - 1)}…` : t;
		}
		return '';
	}

	/** newest first, at most `limit` */
	export function newestItems(items: DigestItem[], limit: number): DigestItem[] {
		const at = (v: DigestItem['finished_at']) => (typeof v === 'number' ? v : v ? Date.parse(v) || 0 : 0);
		return [...items].sort((a, b) => at(b.finished_at) - at(a.finished_at)).slice(0, Math.max(0, limit));
	}
</script>

<script lang="ts">
	// "While you were away": what finished in this chat since you last looked, and what needs you.
	import type { Digest } from '$lib/api/types';
	import { fileUrl } from '$lib/api';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';
	import { needConnector } from '$lib/util/needs';

	interface Props {
		digest: Digest;
		/** show at most this many finished items (newest first) */
		limit?: number;
		/** open a task's place in the chat */
		onopen?: (taskId: string) => void;
		/** answer a need that is not a connector: focus the chat composer */
		onreply?: () => void;
		ondismiss?: () => void;
	}
	let { digest, limit = 5, onopen, onreply, ondismiss }: Props = $props();

	const items = $derived(newestItems(digest.items, limit));
	const more = $derived(Math.max(0, digest.items.length - items.length));
	const dot = (s: DigestItem['status']) =>
		s === 'done' ? 'done' : s === 'failed' || s === 'stopped' ? 'error' : s === 'waiting' ? 'waiting' : 'running';
</script>

{#if items.length || digest.needs_you.length}
	<section class="rise rounded-card border border-border bg-surface px-4 py-3" aria-label="While you were away" data-testid="digest-card">
		<header class="mb-2 flex items-center justify-between gap-3">
			<h2 class="text-label text-fg">While you were away</h2>
			{#if ondismiss}
				<button type="button" class="pressable inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg" aria-label="Dismiss" onclick={ondismiss}>
					<Icon name="x" size={13} />
				</button>
			{/if}
		</header>

		{#if digest.needs_you.length}
			<ul class="mb-2 space-y-1" data-testid="digest-needs">
				{#each digest.needs_you as n, i (n.task_id + '/' + i)}
					<li class="flex items-center gap-2 rounded-lg bg-waiting-soft px-3 py-1.5 text-sm">
						<Dot state="waiting" size={7} />
						<span class="min-w-0 flex-1 truncate text-fg">{n.text || (n.kind === 'approval' ? 'A step is waiting for your answer' : 'The mission needs something from you')}</span>
						{#if n.kind === 'mission_blocked' && needConnector(n.text)}
							<a href="/connectors" class="pressable shrink-0 rounded-md px-2 py-0.5 text-accent hover:bg-hover">Connect</a>
						{:else if n.kind === 'mission_blocked' && onreply}
							<button type="button" class="pressable shrink-0 rounded-md px-2 py-0.5 text-accent hover:bg-hover" onclick={onreply}>Reply</button>
						{:else if onopen}
							<button type="button" class="pressable shrink-0 rounded-md px-2 py-0.5 text-accent hover:bg-hover" onclick={() => onopen?.(n.task_id)}>Answer</button>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}

		{#if items.length}
			<ul class="divide-y divide-border" data-testid="digest-items">
				{#each items as it (it.task_id)}
					{@const line = digestLine(it.summary)}
					<li class="flex items-start gap-2.5 py-2">
						<span class="mt-[7px]"><Dot state={dot(it.status)} size={7} /></span>
						<div class="min-w-0 flex-1">
							{#if onopen}
								<button type="button" class="block max-w-full truncate text-left text-sm text-fg hover:underline" onclick={() => onopen?.(it.task_id)}>{cleanTitle(it.title) || 'Task'}</button>
							{:else}
								<p class="truncate text-sm text-fg">{cleanTitle(it.title) || 'Task'}</p>
							{/if}
							{#if line}<p class="text-sm text-muted">{line}</p>{/if}
							{#if it.status === 'failed'}<p class="text-xs text-danger">Did not finish</p>{/if}
							{#if it.files.length}
								<p class="mt-1 flex flex-wrap gap-1.5">
									{#each it.files.slice(0, 4) as f (f.id)}
										<a href={fileUrl(f.id)} download={f.name} class="pressable inline-flex max-w-[14rem] items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg">
											<Icon name="file" size={11} /><span class="truncate">{f.name}</span>
										</a>
									{/each}
									{#if it.files.length > 4}<span class="text-xs text-subtle">+{it.files.length - 4}</span>{/if}
								</p>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
			{#if more}<p class="pt-1 text-xs text-subtle">and {more} more above</p>{/if}
		{/if}
	</section>
{/if}
