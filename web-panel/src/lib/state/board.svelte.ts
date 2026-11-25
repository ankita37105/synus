// Board state: items per board, folded from the REST list and the `board_item` /
// `board_item_deleted` sync events (live.svelte.ts forwards them to apply()). Every view of a
// board (full page, right-panel tab, Inbox) reads the same items, so a move shows up everywhere.
import {
	BOARD_STATUSES,
	addBoardItem,
	deleteBoardItem,
	listBoard,
	listBoardBots,
	moveBoardItem,
	patchBoardItem,
	type BoardBot,
	type BoardItem,
	type BoardItemInput,
	type BoardMeta,
	type BoardStatus
} from '$lib/api/board';
import { errMessage } from '$lib/api/client';

export interface BoardState {
	meta: BoardMeta | null;
	items: BoardItem[];
	loading: boolean;
	loaded: boolean;
	error: string;
}

/** a board's items of one status, in board order (sort, then oldest first) */
export function itemsOf(items: BoardItem[], status: BoardStatus): BoardItem[] {
	return items.filter((i) => i.status === status).sort((a, b) => a.sort - b.sort || a.created_at - b.created_at);
}

/** insert or replace by id, keeping the list stable */
export function upsertItem(items: BoardItem[], item: BoardItem): BoardItem[] {
	const i = items.findIndex((x) => x.id === item.id);
	if (i < 0) return [...items, item];
	const next = items.slice();
	next[i] = item;
	return next;
}

const blank = (): BoardState => ({ meta: null, items: [], loading: false, loaded: false, error: '' });

class BoardStore {
	boards = $state<Record<string, BoardState>>({});
	bots = $state<BoardBot[]>([]);
	private botsAsked = false;
	/** boards that live in the page only (the design kit): no requests */
	private demos = new Set<string>();

	of(boardId: string): BoardState {
		return this.boards[boardId] ?? blank();
	}

	async load(boardId: string) {
		const cur = (this.boards[boardId] ??= blank());
		cur.loading = true;
		cur.error = '';
		try {
			const r = await listBoard(boardId);
			const b = this.boards[boardId]!;
			b.meta = r.board;
			b.items = r.items;
			b.loaded = true;
		} catch (e) {
			this.boards[boardId]!.error = errMessage(e);
		} finally {
			this.boards[boardId]!.loading = false;
		}
	}

	async loadBots() {
		if (this.botsAsked) return;
		this.botsAsked = true;
		this.bots = await listBoardBots();
	}

	bot(id: string): BoardBot | undefined {
		return this.bots.find((b) => b.id === id);
	}

	private put(item: BoardItem) {
		const b = (this.boards[item.board_id] ??= blank());
		b.items = upsertItem(b.items, item);
	}

	/** show a board from local data only (design kit, tests): loads and changes stay in the page */
	demo(boardId: string, meta: BoardMeta, items: BoardItem[], bots: BoardBot[] = []) {
		this.demos.add(boardId);
		this.boards[boardId] = { meta, items, loading: false, loaded: true, error: '' };
		this.bots = bots;
		this.botsAsked = true;
	}

	async add(boardId: string, body: BoardItemInput): Promise<BoardItem> {
		if (this.demos.has(boardId)) {
			const col = (this.boards[boardId]?.items ?? []).filter((i) => i.status === (body.status ?? 'todo'));
			const t = Math.floor(Date.now() / 1000);
			const local: BoardItem = {
				id: `demo_${t}_${Math.random().toString(36).slice(2, 7)}`,
				board_id: boardId,
				title: body.title,
				status: body.status ?? 'todo',
				assignee_bot_id: body.assignee_bot_id ?? '',
				blocked_reason: body.blocked_reason ?? '',
				ref: body.ref ?? '',
				sort: col.reduce((n, i) => Math.max(n, i.sort), 0) + 1,
				created_at: t,
				updated_at: t
			};
			this.put(local);
			return local;
		}
		const item = await addBoardItem(boardId, body);
		this.put(item);
		return item;
	}

	/** optimistic move; the reason is required for Blocked (the hub says reason_required otherwise) */
	async move(item: BoardItem, status: BoardStatus, reason = ''): Promise<BoardItem> {
		if (status === 'blocked' && !reason.trim()) throw new Error('Say what is blocking it.');
		const before = item;
		this.put({ ...item, status, blocked_reason: status === 'blocked' ? reason.trim() : '' });
		if (this.demos.has(item.board_id)) return this.boards[item.board_id]!.items.find((i) => i.id === item.id) ?? item;
		try {
			const saved = await moveBoardItem(item.id, { status, ...(status === 'blocked' ? { blocked_reason: reason.trim() } : {}) });
			this.put(saved);
			return saved;
		} catch (e) {
			this.put(before);
			throw e;
		}
	}

	async patch(item: BoardItem, patch: Parameters<typeof patchBoardItem>[1]): Promise<BoardItem> {
		if (this.demos.has(item.board_id)) {
			const local = { ...item, ...patch, updated_at: Math.floor(Date.now() / 1000) } as BoardItem;
			this.put(local);
			return local;
		}
		const saved = await patchBoardItem(item.id, patch);
		this.put(saved);
		return saved;
	}

	async remove(item: BoardItem) {
		if (!this.demos.has(item.board_id)) await deleteBoardItem(item.id);
		this.drop(item.board_id, item.id);
	}

	private drop(boardId: string, id: string) {
		const b = this.boards[boardId];
		if (b) b.items = b.items.filter((i) => i.id !== id);
	}

	/** sync events from live.apply */
	apply(kind: string, payload: unknown) {
		const p = payload as { item?: BoardItem; id?: string; board_id?: string } | null;
		if (kind === 'board_item' && p?.item?.id && BOARD_STATUSES.includes(p.item.status)) {
			// a board nobody opened yet stays unloaded: it fetches the full list when it opens
			if (this.boards[p.item.board_id]) this.put(p.item);
		} else if (kind === 'board_item_deleted' && p?.id && p.board_id) {
			this.drop(p.board_id, p.id);
		}
	}

	reset() {
		this.boards = Object.fromEntries(Object.entries(this.boards).filter(([id]) => this.demos.has(id)));
		this.bots = this.demos.size ? this.bots : [];
		this.botsAsked = false;
	}
}

export const board = new BoardStore();
