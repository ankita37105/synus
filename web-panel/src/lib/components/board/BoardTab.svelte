<script lang="ts">
	// Compact board for the right panel: one section per status, rows instead of columns, the same
	// move menu and Blocked reason as the full board. Props: boardId (a project id or a bot id).
	import { untrack } from 'svelte';
	import { BOARD_STATUSES, type BoardStatus } from '$lib/api/board';
	import { board, itemsOf } from '$lib/state/board.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import BoardCard from './BoardCard.svelte';
	import ReasonForm from './ReasonForm.svelte';
	import { MoveFlow } from './moveFlow.svelte';
	import { STATUS_LABEL } from './boardUtil';

	interface Props {
		boardId: string;
		/** link to the full board page, shown under the list */
		fullHref?: string;
	}
	let { boardId, fullHref }: Props = $props();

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

	let draft = $state('');
	async function add(e: SubmitEvent) {
		e.preventDefault();
		const t = draft.trim();
		if (!t) return;
		if (await flow.add(boardId, t, 'todo')) draft = '';
	}
	const used = $derived(BOARD_STATUSES.filter((s: BoardStatus) => itemsOf(bs.items, s).length));
</script>

<div class="flex flex-col gap-4" data-testid="board-tab" data-board-id={boardId}>
	<form onsubmit={add}>
		<label class="sr-only" for="bt-add-{boardId}">Add an item</label>
		<input
			id="bt-add-{boardId}"
			class="h-8 coarse:h-11 w-full rounded-ctl border border-border bg-transparent px-2.5 text-sm coarse:text-[16px] text-fg placeholder:text-subtle focus:border-input-border"
			placeholder="+ Add item to To do"
			maxlength="200"
			bind:value={draft}
			data-testid="board-tab-add"
		/>
	</form>
	{#if flow.notice}<p class="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger" role="alert">{flow.notice}</p>{/if}

	{#if bs.error && !bs.loaded}
		<p class="text-sm text-danger" role="alert" data-testid="board-tab-error">{bs.error}</p>
	{:else if !bs.loaded}
		<div class="flex justify-center py-8"><Spinner size={16} /></div>
	{:else if !used.length}
		<p class="py-6 text-center text-sm text-muted" data-testid="board-tab-empty">No items yet. Add what needs doing above.</p>
	{:else}
		{#each used as status (status)}
			{@const col = itemsOf(bs.items, status)}
			<section aria-label={STATUS_LABEL[status]} data-testid="board-tab-section" data-status={status}>
				<h4 class="mb-1.5 flex items-center gap-2 text-xs font-medium uppercase tracking-wide {status === 'blocked' ? 'text-waiting' : 'text-subtle'}">
					{STATUS_LABEL[status]} <span class="tabular-nums">{col.length}</span>
				</h4>
				<ul class="flex flex-col gap-1.5">
					{#each col as item (item.id)}
						<BoardCard {item} bots={board.bots} compact draggable={false} onmove={(s) => flow.request(item, s)}
 onassign={(b) => flow.assign(item, b)} />
						{#if flow.pending?.id === item.id}
							<li class="list-none"><ReasonForm title={item.title} busy={flow.busy} error={flow.error} onsubmit={(r) => flow.confirm(r)} oncancel={() => flow.cancel()} /></li>
						{/if}
					{/each}
				</ul>
			</section>
		{/each}
	{/if}
	{#if fullHref}<a href={fullHref} class="inline-flex coarse:min-h-11 items-center text-sm text-accent hover:underline" data-testid="board-tab-full">Open the full board</a>{/if}
</div>
