<script lang="ts">
	// The board: four columns (To do, In progress, Blocked, Done). Drag a card to another column, or
	// use the Move menu on the card (keyboard). Moving to Blocked asks for a reason first.
	import { untrack } from 'svelte';
	import { BOARD_STATUSES, type BoardItem, type BoardStatus } from '$lib/api/board';
	import { board, itemsOf } from '$lib/state/board.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Button from '$lib/components/Button.svelte';
	import BoardCard from './BoardCard.svelte';
	import ReasonForm from './ReasonForm.svelte';
	import { MoveFlow } from './moveFlow.svelte';
	import { STATUS_LABEL } from './boardUtil';

	interface Props {
		boardId: string;
		/** show the board's name above the columns */
		showTitle?: boolean;
	}
	let { boardId, showTitle = false }: Props = $props();

	const flow = new MoveFlow();
	const bs = $derived(board.of(boardId));

	$effect(() => {
		const id = boardId;
		const s = board.boards[id];
		untrack(() => {
			if (!s || (!s.loaded && !s.loading && !s.error)) void board.load(id);
			void board.loadBots();
		});
	});

	// ---- add ----
	let drafts = $state<Record<string, string>>({});
	async function add(e: SubmitEvent, status: BoardStatus) {
		e.preventDefault();
		const t = (drafts[status] ?? '').trim();
		if (!t) return;
		if (await flow.add(boardId, t, status)) drafts[status] = '';
	}

	// ---- drag and drop (HTML5) ----
	let dragging = $state('');
	let over = $state<BoardStatus | ''>('');
	function dragStart(e: DragEvent, item: BoardItem) {
		dragging = item.id;
		e.dataTransfer?.setData('text/plain', item.id);
		if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
	}
	function drop(e: DragEvent, status: BoardStatus) {
		e.preventDefault();
		const id = e.dataTransfer?.getData('text/plain') || dragging;
		dragging = '';
		over = '';
		const item = bs.items.find((i) => i.id === id);
		if (item) flow.request(item, status);
	}

	const total = $derived(bs.items.length);
</script>

<section class="w-full" aria-label="Board" data-testid="board" data-board-id={boardId}>
	{#if showTitle && bs.meta?.name}
		<h2 class="mb-3 text-label text-fg" data-testid="board-title">{bs.meta.name}</h2>
	{/if}

	{#if flow.notice}<p class="mb-3 rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="board-notice">{flow.notice}</p>{/if}

	{#if bs.error && !bs.loaded}
		<div data-testid="board-error">
			<EmptyState icon="alert" title="Could not load the board" body={bs.error}>
				<Button size="sm" onclick={() => board.load(boardId)}>Try again</Button>
			</EmptyState>
		</div>
	{:else if !bs.loaded}
		<div class="flex justify-center py-16" data-testid="board-loading"><Spinner size={18} /></div>
	{:else}
		<div class="grid gap-3 overflow-x-auto pb-2 sm:grid-cols-2 xl:grid-cols-4" data-testid="board-columns">
			{#each BOARD_STATUSES as status (status)}
				{@const col = itemsOf(bs.items, status)}
				{@const blockedCol = status === 'blocked'}
				<div
					class="flex min-h-40 min-w-0 flex-col rounded-card border p-2.5 transition-colors {over === status
						? 'border-accent bg-accent-soft'
						: blockedCol
							? 'border-waiting/30 bg-bg'
							: 'border-border bg-bg'}"
					role="group"
					aria-label="{STATUS_LABEL[status]}, {col.length} item{col.length === 1 ? '' : 's'}"
					data-testid="board-column"
					data-status={status}
					ondragover={(e) => {
						e.preventDefault();
						over = status;
					}}
					ondragleave={() => (over = over === status ? '' : over)}
					ondrop={(e) => drop(e, status)}
				>
					<h3 class="mb-2 flex items-center gap-2 px-1 text-xs font-medium uppercase tracking-wide {blockedCol ? 'text-waiting' : 'text-subtle'}">
						{STATUS_LABEL[status]}
						<span class="tabular-nums" data-testid="board-column-count">{col.length}</span>
					</h3>
					<ul class="flex flex-1 flex-col gap-2" aria-label="{STATUS_LABEL[status]} items">
						{#each col as item (item.id)}
							<BoardCard
								{item}
								bots={board.bots}
								onmove={(s) => flow.request(item, s)}
 onassign={(b) => flow.assign(item, b)}
								ondelete={() => flow.remove(item)}
								ondragstart={(e) => dragStart(e, item)}
								ondragend={() => ((dragging = ''), (over = ''))}
							/>
							{#if flow.pending?.id === item.id}
								<li class="list-none">
									<ReasonForm title={item.title} busy={flow.busy} error={flow.error} onsubmit={(r) => flow.confirm(r)} oncancel={() => flow.cancel()} />
								</li>
							{/if}
						{/each}
					</ul>
					<form class="mt-2" onsubmit={(e) => add(e, status)}>
						<label class="sr-only" for="add-{boardId}-{status}">Add to {STATUS_LABEL[status]}</label>
						<input
							id="add-{boardId}-{status}"
							class="h-8 coarse:h-11 w-full rounded-ctl border border-transparent bg-transparent px-2.5 text-sm coarse:text-[16px] text-fg placeholder:text-subtle hover:border-border focus:border-input-border"
							placeholder="+ Add item"
							maxlength="200"
							bind:value={drafts[status]}
							data-testid="board-add-input"
							data-status={status}
						/>
					</form>
				</div>
			{/each}
		</div>
		{#if !total}
			<p class="mt-3 text-center text-sm text-muted" data-testid="board-empty">Nothing here yet. Add the first item in any column.</p>
		{/if}
	{/if}
</section>
