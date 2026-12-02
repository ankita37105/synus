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

	async function toggle(emoji: string, on: boolean) {
		const before = message.reactions ?? [];
		const next = withReaction(before, emoji, on);
		live.setReactions(message.thread_id, message.id, next);
		const n = next.find((r) => r.emoji === emoji)?.count ?? 0;
		announce = `${emoji} ${on ? 'added' : 'removed'}, ${n} ${n === 1 ? 'reaction' : 'reactions'}`;
		try {
			live.setReactions(message.thread_id, message.id, await api.setReaction(message.id, emoji, on));
		} catch {
			live.setReactions(message.thread_id, message.id, before);
			toast.err('Could not save the reaction.');
		}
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
