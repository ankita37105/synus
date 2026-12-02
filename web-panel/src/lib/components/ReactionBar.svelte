<script module lang="ts">
	import type { Reaction as Rx } from '$lib/api/types';
	interface Queue {
		/** what the hub last confirmed (or what the chat showed before the first pending toggle) */
		confirmed: Rx[];
		pending: { emoji: string; on: boolean }[];
		running: boolean;
	}
	/** toggles are sent one at a time per message, so responses can never arrive out of order */
	const queues = new Map<string, Queue>();
</script>

<script lang="ts">
	// Emoji reactions under a message: chips (emoji + count, highlighted when mine, click toggles) and
	// an add button that opens a six-emoji picker. The two parts are separate so a bubble can show
	// the chips under itself and keep the add button in its hover action row:
	//   <ReactionBar {message} showAdd={false} />   chips
	//   <ReactionBar {message} showChips={false} /> add button
	// A toggle updates the chat at once and rolls back with a toast if the hub refuses.
	import type { Message, Reaction } from '$lib/api/types';
	import { api } from '$lib/api';
	import Icon from '$lib/components/Icon.svelte';
	import { live } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { QUICK_REACTIONS, chipLabel, withReaction } from '$lib/util/reactions';

	interface Props {
		message: Message;
		showChips?: boolean;
		showAdd?: boolean;
		/** opens the picker above (default) or below the add button */
		direction?: 'up' | 'down';
		/** the picker is open (bindable, so a bubble can keep its hover row visible) */
		open?: boolean;
	}
	let { message, showChips = true, showAdd = true, direction = 'up', open = $bindable(false) }: Props = $props();

	let announce = $state('');
	let root = $state<HTMLElement>();
	let addBtn = $state<HTMLButtonElement>();
	const reactions = $derived<Reaction[]>(message.reactions ?? []);
	const mineSet = $derived(new Set(reactions.filter((r) => r.mine).map((r) => r.emoji)));

	function shown(q: Queue): Rx[] {
		return q.pending.reduce((l, p) => withReaction(l, p.emoji, p.on), q.confirmed);
	}

	async function toggle(emoji: string, on: boolean) {
		const threadId = message.thread_id;
		const id = message.id;
		const key = `${threadId}/${id}`;
		let q = queues.get(key);
		if (!q) {
			q = { confirmed: message.reactions ?? [], pending: [], running: false };
			queues.set(key, q);
		}
		q.pending.push({ emoji, on });
		const next = shown(q);
		live.setReactions(threadId, id, next);
		const n = next.find((r) => r.emoji === emoji)?.count ?? 0;
		announce = `${emoji} ${on ? 'added' : 'removed'}, ${n} ${n === 1 ? 'reaction' : 'reactions'}`;
		if (q.running) return;
		q.running = true;
		while (q.pending.length) {
			const op = q.pending[0]!;
			try {
				q.confirmed = await api.setReaction(id, op.emoji, op.on);
				q.pending.shift();
			} catch {
				// drop only the failed toggle; later ones stay on top of the last confirmed state
				q.pending.shift();
				toast.err('Could not save the reaction.');
			}
			live.setReactions(threadId, id, shown(q));
		}
		q.running = false;
		queues.delete(key);
	}

	function pick(emoji: string) {
		open = false;
		addBtn?.focus();
		void toggle(emoji, !mineSet.has(emoji));
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && open) {
			e.stopPropagation();
			open = false;
			addBtn?.focus();
		}
	}

	function onfocusout(e: FocusEvent) {
		const to = e.relatedTarget as Node | null;
		if (open && to && root && !root.contains(to)) open = false;
	}

	function onwindowpointer(e: PointerEvent) {
		if (open && root && !root.contains(e.target as Node)) open = false;
	}
</script>

<svelte:window onpointerdown={onwindowpointer} />

<span class="sr-only" role="status" aria-live="polite" data-testid="reaction-status">{announce}</span>

{#if showChips && reactions.length}
	<div class="ml-1 mt-1 flex flex-wrap gap-1" role="group" aria-label="Reactions" data-testid="reaction-chips">
		{#each reactions as r (r.emoji)}
			<button
				type="button"
				class="pressable inline-flex h-7 coarse:h-11 items-center gap-1 rounded-full border px-2 text-sm {r.mine
					? 'border-accent bg-accent-soft text-fg'
					: 'border-border bg-bubble-bot text-subtle hover:bg-hover hover:text-fg'}"
				aria-pressed={r.mine}
				aria-label={chipLabel(r)}
				data-testid="reaction-chip"
				data-emoji={r.emoji}
				onclick={() => toggle(r.emoji, !r.mine)}
			>
				<span aria-hidden="true">{r.emoji}</span>
				<span class="tabular-nums text-micro" aria-hidden="true">{r.count}</span>
			</button>
		{/each}
	</div>
{/if}

{#if showAdd}
	<span class="relative inline-flex" bind:this={root} {onkeydown} {onfocusout} role="presentation">
		<button
			bind:this={addBtn}
			type="button"
			class="pressable flex h-8 w-8 coarse:h-11 coarse:w-11 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg"
			aria-haspopup="dialog"
			aria-expanded={open}
			aria-label="Add reaction"
			data-testid="reaction-add"
			onclick={() => (open = !open)}
		>
			<Icon name="smile" size={18} />
		</button>
		{#if open}
			<div
				class="absolute left-0 z-30 flex gap-0.5 rounded-full border border-border bg-surface p-1 shadow-lg {direction === 'up' ? 'bottom-full mb-1' : 'top-full mt-1'}"
				role="group"
				aria-label="Pick a reaction"
				data-testid="reaction-picker"
			>
				{#each QUICK_REACTIONS as e (e)}
					<button
						type="button"
						class="pressable flex h-9 w-9 coarse:h-11 coarse:w-11 items-center justify-center rounded-full text-lg hover:bg-hover {mineSet.has(e) ? 'bg-accent-soft' : ''}"
						aria-label={mineSet.has(e) ? `Remove ${e}` : `React with ${e}`}
						aria-pressed={mineSet.has(e)}
						data-testid="reaction-pick"
						data-emoji={e}
						onclick={() => pick(e)}
					>
						{e}
					</button>
				{/each}
			</div>
		{/if}
	</span>
{/if}
