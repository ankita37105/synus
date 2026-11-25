<script module lang="ts">
	// Key points of a task's final answer: its bullet lines (markdown "-", "*", "•", "1."), else
	// nothing. Markdown links and emphasis are reduced to their text; each point is kept short.
	export function keyPoints(text: string | undefined, max = 4): string[] {
		if (!text) return [];
		const out: string[] = [];
		let inCode = false;
		for (const raw of text.split('\n')) {
			const line = raw.trim();
			if (line.startsWith('```')) {
				inCode = !inCode;
				continue;
			}
			if (inCode) continue;
			const m = /^(?:[-*•+]|\d{1,2}[.)])\s+(.+)$/.exec(line);
			if (!m) continue;
			const t = m[1]!
				.replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
				.replace(/\*\*|__|`/g, '')
				.replace(/(^|\s)[*_]([^*_]+)[*_](?=\s|$|[.,;:!?])/g, '$1$2')
				.trim();
			if (!t || /^\[[ xX]\]$/.test(t)) continue;
			out.push(t.length > 160 ? `${t.slice(0, 159)}…` : t);
			if (out.length >= max) break;
		}
		return out;
	}

	/** answers shorter than this are shown in full below anyway: no key points */
	export const POINTS_MIN_CHARS = 400;
</script>

<script lang="ts">
	// Findings first: the headline of a finished run (status and duration, never cut short), the
	// key points of the answer, the files it made, its helpers (click opens one) and a quiet
	// "Show work" toggle with a one-line tally; the step list is the `children` snippet.
	import type { Snippet } from 'svelte';
	import type { FileInfo, SubAgent } from '$lib/api/types';
	import { fileUrl } from '$lib/api';
	import { preview } from '$lib/state/preview.svelte';
	import { agentsPanel } from '$lib/state/agents.svelte';
	import { canPreview } from '$lib/util/preview';
	import { KIND_ICON, fileKind } from '$lib/util/files';
	import AgentFace from './agents/AgentFace.svelte';
	import { plainStatus } from './agents/meta';
	import Icon from './Icon.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		taskId: string;
		/** "Thought for 4m 12s", "Stopped after 2m", "Failed after 30s" */
		headline: string;
		status: 'done' | 'stopped' | 'failed';
		/** the task's final answer (markdown) */
		answer?: string;
		files?: FileInfo[];
		helpers?: SubAgent[];
		/** all helpers of the task (for "Show all N") */
		helperTotal?: number;
		/** "12 searches · 3 pages read" */
		tally?: string;
		/** steps exist: the Show work toggle is live */
		hasWork?: boolean;
		open?: boolean;
		ontoggle?: () => void;
		/** extra chips after the headline (server, Auto model) */
		meta?: Snippet;
		children?: Snippet;
	}
	let {
		taskId,
		headline,
		status,
		answer = '',
		files = [],
		helpers = [],
		helperTotal = helpers.length,
		tally = '',
		hasWork = false,
		open = false,
		ontoggle,
		meta,
		children
	}: Props = $props();

	const points = $derived(answer.trim().length >= POINTS_MIN_CHARS ? keyPoints(answer) : []);
</script>

<div class="space-y-2" data-testid="findings" data-status={status}>
	<div class="flex min-w-0 flex-wrap items-center gap-x-1 gap-y-1">
		<button
			type="button"
			class="pressable -ml-1 inline-flex min-w-0 max-w-full items-center gap-2 rounded-full py-1 coarse:min-h-11 pl-1 pr-3 text-label text-muted hover:text-fg"
			aria-expanded={hasWork ? open : undefined}
			disabled={!hasWork}
			onclick={() => ontoggle?.()}
			data-testid="findings-headline"
		>
			{#if status === 'failed'}<Dot state="error" />{:else if status === 'stopped'}<Icon name="stop" size={13} class="text-subtle" />{:else}<Icon name="check" size={14} class="text-done" />{/if}
			<span class="shrink-0 whitespace-nowrap font-normal">{headline}</span>
			{#if hasWork}
				{#if tally}<span class="hidden min-w-0 truncate text-xs font-normal text-subtle sm:inline" data-testid="findings-tally">· {tally}</span>{/if}
				<span class="shrink-0 text-xs font-normal text-subtle">· {open ? 'Hide work' : 'Show work'}</span>
				<Icon name="chevron-right" size={13} class="shrink-0 text-subtle transition-transform {open ? 'rotate-90' : ''}" />
			{/if}
		</button>
		{@render meta?.()}
	</div>

	{#if points.length}
		<ul class="space-y-1 pl-1 text-sm text-fg/90" data-testid="findings-points">
			{#each points as p, i (i)}
				<li class="flex gap-2"><span class="mt-[0.55em] h-1 w-1 shrink-0 rounded-full bg-subtle" aria-hidden="true"></span><span class="min-w-0">{p}</span></li>
			{/each}
		</ul>
	{/if}

	{#if files.length}
		<div class="flex flex-wrap gap-1.5" data-testid="findings-files">
			{#each files.slice(0, 8) as f (f.id)}
				{#if canPreview(f.name, f.mime)}
					<button
						type="button"
						class="pressable inline-flex max-w-[14rem] items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted hover:bg-surface hover:text-fg"
						title="Preview {f.name}"
						data-testid="findings-file"
						onclick={() => preview.show(f)}
					><Icon name={KIND_ICON[fileKind(f.name, f.mime)]} size={12} /><span class="truncate">{f.name}</span></button>
				{:else}
					<a
						href={fileUrl(f.id)}
						download={f.name}
						class="pressable inline-flex max-w-[14rem] items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted hover:bg-surface hover:text-fg"
						title="Download {f.name}"
						data-testid="findings-file"
					><Icon name={KIND_ICON[fileKind(f.name, f.mime)]} size={12} /><span class="truncate">{f.name}</span></a>
				{/if}
			{/each}
			{#if files.length > 8}<span class="self-center text-xs text-subtle">+{files.length - 8} more</span>{/if}
		</div>
	{/if}

	{#if helpers.length}
		<div class="flex flex-wrap items-center gap-1" data-testid="task-agents">
			{#each helpers as a (a.id)}
				{@const on = agentsPanel.main && agentsPanel.selectedId === a.id}
				<button
					type="button"
					class="pressable inline-flex items-center gap-1.5 rounded-full border py-0.5 pl-0.5 pr-2 {on ? 'border-accent bg-surface' : 'border-transparent hover:border-border hover:bg-surface'}"
					data-testid="agent-pill"
					data-agent-id={a.id}
					data-status={a.status}
					title="{a.name}: {plainStatus(a)}"
					aria-label="Open {a.name}"
					onclick={() => agentsPanel.talk(taskId, a.id)}
				>
					<AgentFace id={a.id} name={a.name} status={a.status} size={20} cut="var(--bg)" />
					<span class="max-w-[8rem] truncate text-xs text-muted">{a.name}</span>
				</button>
			{/each}
			{#if helperTotal > helpers.length}
				<button
					type="button"
					class="pressable inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg"
					data-testid="agents-show-all"
					onclick={() => agentsPanel.show(taskId)}
				>Show all {helperTotal} agents <Icon name="chevron-right" size={12} /></button>
			{/if}
		</div>
	{/if}

	{#if open && hasWork}{@render children?.()}{/if}
</div>
