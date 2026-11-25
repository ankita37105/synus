<script module lang="ts">
	import type { MemoryKind } from '$lib/api/types';

	export const KIND_LABEL: Record<MemoryKind, string> = {
		fact: 'Fact',
		decision: 'Decision',
		result: 'Result',
		file: 'File',
		preference: 'Preference',
		note: 'Note'
	};
	export const KIND_TONE: Record<MemoryKind, 'neutral' | 'accent' | 'ok' | 'warn'> = {
		fact: 'neutral',
		decision: 'accent',
		result: 'ok',
		file: 'neutral',
		preference: 'warn',
		note: 'neutral'
	};
</script>

<script lang="ts">
	// Shared memory rows: the text, a kind tag, "server · project · time" and a delete button that asks first.
	import type { Memory } from '$lib/api/types';
	import { ago } from '$lib/util/time';
	import Badge from '../Badge.svelte';
	import Icon from '../Icon.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';

	interface Props {
		memories: Memory[];
		/** server id -> name (falls back to the memory's own node_name) */
		serverName?: (id: string) => string | undefined;
		projectName?: (id: string) => string | undefined;
		/** bot id -> name, for the "Only <bot>" chip of a bot's own memory */
		botName?: (id: string) => string | undefined;
		ondelete: (m: Memory) => void | Promise<void>;
	}
	let { memories, serverName, projectName, botName, ondelete }: Props = $props();

	let pending = $state<Memory | null>(null);

	function meta(m: Memory): string {
		const server = (m.node_id && serverName?.(m.node_id)) || m.node_name || '';
		const project = (m.project_id && projectName?.(m.project_id)) || m.project_name || '';
		return [server, project, ago(m.created_at)].filter(Boolean).join(' · ');
	}
	function scopeText(m: Memory): string {
		if (m.scope !== 'bot') return 'Shared';
		const n = (m.bot_id && botName?.(m.bot_id)) || '';
		return n ? `Only ${n}` : 'One bot only';
	}
	async function confirm() {
		const m = pending;
		if (!m) return;
		try {
			await ondelete(m);
		} finally {
			pending = null;
		}
	}
</script>

<ul class="divide-y divide-border" data-testid="memory-list">
	{#each memories as m (m.id)}
		<li class="group flex items-start gap-3 py-3" data-testid="memory-row" data-kind={m.kind}>
			<div class="min-w-0 flex-1">
				<p class="text-base text-fg">{m.text}</p>
				<div class="mt-1 flex flex-wrap items-center gap-2">
					<Badge tone={KIND_TONE[m.kind] ?? 'neutral'}>{KIND_LABEL[m.kind] ?? m.kind}</Badge>
					{#if m.scope}
						<span data-testid="memory-scope" data-scope={m.scope}><Badge tone={m.scope === 'bot' ? 'accent' : 'neutral'}>{scopeText(m)}</Badge></span>
					{/if}
					<span class="meta" data-testid="memory-meta">{meta(m)}</span>
				</div>
			</div>
			<button
				type="button"
				class="pressable mt-0.5 inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-subtle opacity-100 hover:bg-hover hover:text-danger focus-visible:opacity-100 md:opacity-0 md:group-hover:opacity-100"
				aria-label="Delete memory"
				title="Delete"
				onclick={() => (pending = m)}
				data-testid="memory-delete"
			>
				<Icon name="trash" size={15} />
			</button>
		</li>
	{/each}
</ul>

<ConfirmModal
	open={!!pending}
	title="Delete this memory?"
	body={pending ? `Your agents on every server will stop seeing it: “${pending.text.length > 140 ? `${pending.text.slice(0, 139)}…` : pending.text}”` : ''}
	confirmLabel="Delete"
	danger
	onconfirm={confirm}
	onclose={() => (pending = null)}
/>
