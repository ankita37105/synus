// Move / add flow shared by Board and BoardTab: asks for a reason before a card goes to Blocked,
// calls the store, and keeps one error line.
import type { BoardItem, BoardStatus } from '$lib/api/board';
import { errMessage } from '$lib/api/client';
import { board } from '$lib/state/board.svelte';

export class MoveFlow {
	/** the card waiting for a Blocked reason */
	pending = $state<BoardItem | null>(null);
	busy = $state(false);
	error = $state('');
	/** a one-line message above the board (a failed move, a full board) */
	notice = $state('');

	request(item: BoardItem, status: BoardStatus) {
		this.notice = '';
		if (status === item.status) return;
		if (status === 'blocked') {
			this.pending = item;
			this.error = '';
			return;
		}
		void this.run(item, status, '');
	}

	async confirm(reason: string) {
		const item = this.pending;
		if (!item) return;
		this.busy = true;
		this.error = '';
		try {
			await board.move(item, 'blocked', reason);
			this.pending = null;
		} catch (e) {
			this.error = errMessage(e);
		} finally {
			this.busy = false;
		}
	}

	cancel() {
		this.pending = null;
		this.error = '';
	}

	private async run(item: BoardItem, status: BoardStatus, reason: string) {
		try {
			await board.move(item, status, reason);
		} catch (e) {
			this.notice = errMessage(e);
		}
	}

	async add(boardId: string, title: string, status: BoardStatus): Promise<boolean> {
		this.notice = '';
		try {
			await board.add(boardId, { title, status });
			return true;
		} catch (e) {
			this.notice = errMessage(e);
			return false;
		}
	}

	/** set or clear the assignee bot (an empty id clears it) */
	async assign(item: BoardItem, botId: string) {
		this.notice = '';
		if (botId === item.assignee_bot_id) return;
		try {
			await board.patch(item, { assignee_bot_id: botId });
		} catch (e) {
			this.notice = errMessage(e);
		}
	}

	async remove(item: BoardItem) {
		this.notice = '';
		try {
			await board.remove(item);
		} catch (e) {
			this.notice = errMessage(e);
		}
	}
}
