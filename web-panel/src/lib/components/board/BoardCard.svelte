<script lang="ts">
	// One board item, built from the WorkCard pattern: title, assignee avatar, a quiet meta line and,
	// for Blocked, the reason on a warning tint. Draggable, with a Move menu as the keyboard fallback.
	import { BOARD_STATUSES, type BoardBot, type BoardItem, type BoardStatus } from '$lib/api/board';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { STATUS_LABEL, botLook } from './boardUtil';

	interface Props {
		item: BoardItem;
		bots?: BoardBot[];
		compact?: boolean;
		draggable?: boolean;
		onmove?: (status: BoardStatus) => void;
		onassign?: (botId: string) => void;
		ondelete?: () => void;
		ondragstart?: (e: DragEvent) => void;
		ondragend?: (e: DragEvent) => void;
	}
	let { item, bots = [], compact = false, draggable = true, onmove, onassign, ondelete, ondragstart, ondragend }: Props = $props();

	const bot = $derived(bots.find((b) => b.id === item.assignee_bot_id));
	const blocked = $derived(item.status === 'blocked');
</script>

<li
	class="rise group relative rounded-card border px-3 py-2.5 text-left {blocked
		? 'border-waiting/40 bg-waiting-soft'
		: 'border-border bg-surface'} {draggable ? 'cursor-grab active:cursor-grabbing' : ''}"
	{draggable}
	data-testid="board-card"
	data-id={item.id}
	data-status={item.status}
	{ondragstart}
	{ondragend}
>
	<div class="flex items-start gap-2.5">
		{#if item.assignee_bot_id}
			<span class="mt-0.5 shrink-0" data-testid="board-card-assignee" title={bot?.name ?? item.assignee_bot_id}>
				<BotAvatar look={botLook(bot, item.assignee_bot_id)} size="sm" label={bot?.name ?? 'Assigned bot'} />
			</span>
		{/if}
		<div class="min-w-0 flex-1">
			<p class="text-sm font-medium text-fg {compact ? 'truncate' : 'break-words'}" data-testid="board-card-title">{item.title}</p>
			{#if blocked}
				<p class="mt-1 flex items-start gap-1.5 text-meta text-fg-2" data-testid="board-card-reason">
					<Icon name="alert" size={12} class="mt-0.5 shrink-0 text-waiting" />
					<span class="min-w-0 break-words"><span class="sr-only">Blocked: </span>{item.blocked_reason}</span>
				</p>
			{/if}
		</div>
		{#if ondelete}
			<button
				type="button"
				class="pressable grid h-6 w-6 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-full text-subtle opacity-0 hover:bg-hover hover:text-fg focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:none)]:opacity-100"
				aria-label="Delete {item.title}"
				data-testid="board-card-delete"
				onclick={ondelete}
			>
				<Icon name="trash" size={12} />
			</button>
		{/if}
	</div>
	{#if onmove || (onassign && bots.length)}
		<div class="mt-2 flex flex-wrap items-center gap-1.5">
			{#if onmove}
			<label class="sr-only" for="mv-{item.id}">Move {item.title}</label>
			<select
				id="mv-{item.id}"
				class="pressable h-6 coarse:h-11 max-w-full rounded-full border border-border bg-transparent px-2 text-micro coarse:text-[16px] text-muted hover:bg-hover hover:text-fg"
				data-testid="board-move"
				value={item.status}
				aria-label="Move {item.title}"
				onchange={(e) => {
					const v = e.currentTarget.value as BoardStatus;
					e.currentTarget.value = item.status; // the store decides; keep the control honest until it does
					if (v !== item.status) onmove?.(v);
				}}
			>
				{#each BOARD_STATUSES as s (s)}<option value={s}>{STATUS_LABEL[s]}</option>{/each}
			</select>
			{/if}
			{#if onassign && bots.length}
				<label class="sr-only" for="as-{item.id}">Assign {item.title}</label>
				<select
					id="as-{item.id}"
					class="pressable h-6 coarse:h-11 max-w-full rounded-full border border-border bg-transparent px-2 text-micro text-muted hover:bg-hover hover:text-fg"
					data-testid="board-assign"
					value={item.assignee_bot_id}
					aria-label="Assign {item.title}"
					onchange={(e) => {
						const v = e.currentTarget.value;
						e.currentTarget.value = item.assignee_bot_id; // the store decides
						onassign?.(v);
					}}
				>
					<option value="">Unassigned</option>
					{#each bots as b (b.id)}<option value={b.id}>{b.name}</option>{/each}
				</select>
			{/if}
		</div>
	{/if}
</li>
