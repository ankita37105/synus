// Board: four columns, a move (menu) changes the column, Blocked needs a reason, sync events update it.
import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { BoardItem } from '$lib/api/board';
import { board } from '$lib/state/board.svelte';
import Board from './Board.svelte';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});

const item = (n: number, status: BoardItem['status'], reason = ''): BoardItem => ({
	id: `i${n}`,
	board_id: 'b1',
	title: `Item ${n}`,
	status,
	assignee_bot_id: '',
	blocked_reason: reason,
	ref: '',
	sort: n,
	created_at: n,
	updated_at: n
});

function show() {
	board.demo('b1', { id: 'b1', kind: 'project', name: 'P' }, [item(1, 'todo'), item(2, 'in_progress'), item(3, 'blocked', 'No key'), item(4, 'done')]);
	comps.push(mount(Board, { target: document.body, props: { boardId: 'b1' } }));
	flushSync();
}
const col = (s: string) => document.querySelector<HTMLElement>(`[data-testid="board-column"][data-status="${s}"]`)!;
const tick = () => new Promise((r) => setTimeout(r, 0));

describe('Board', () => {
	it('renders the four columns with their cards and the blocked reason', () => {
		show();
		const cols = [...document.querySelectorAll('[data-testid="board-column"]')].map((c) => c.getAttribute('data-status'));
		expect(cols).toEqual(['todo', 'in_progress', 'blocked', 'done']);
		expect(col('todo').textContent).toContain('Item 1');
		expect(col('blocked').querySelector('[data-testid="board-card-reason"]')!.textContent).toContain('No key');
	});

	it('the Move menu moves a card to another column', async () => {
		show();
		const sel = col('todo').querySelector<HTMLSelectElement>('[data-testid="board-move"]')!;
		sel.value = 'done';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		await tick();
		flushSync();
		expect(col('todo').textContent).not.toContain('Item 1');
		expect(col('done').textContent).toContain('Item 1');
	});

	it('the Assign menu sets and clears the assignee bot', async () => {
		show();
		board.bots = [{ id: 'bot1', name: 'Ada' }];
		flushSync();
		const sel = col('todo').querySelector<HTMLSelectElement>('[data-testid="board-assign"]')!;
		sel.value = 'bot1';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		await tick();
		flushSync();
		expect(board.of('b1').items.find((i) => i.id === 'i1')!.assignee_bot_id).toBe('bot1');
		expect(col('todo').querySelector('[data-testid="board-card-assignee"]')).not.toBeNull();
		const sel2 = col('todo').querySelector<HTMLSelectElement>('[data-testid="board-assign"]')!;
		sel2.value = '';
		sel2.dispatchEvent(new Event('change', { bubbles: true }));
		await tick();
		expect(board.of('b1').items.find((i) => i.id === 'i1')!.assignee_bot_id).toBe('');
	});

	it('moving to Blocked asks for a reason and refuses an empty one', async () => {
		show();
		const sel = col('in_progress').querySelector<HTMLSelectElement>('[data-testid="board-move"]')!;
		sel.value = 'blocked';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();
		const form = document.querySelector<HTMLFormElement>('[data-testid="board-reason-form"]')!;
		expect(form).toBeTruthy();
		// the card has not moved yet
		expect(col('in_progress').textContent).toContain('Item 2');
		form.requestSubmit();
		flushSync();
		expect(document.querySelector('[data-testid="board-reason-error"]')!.textContent).toContain('blocking');
		expect(col('in_progress').textContent).toContain('Item 2');

		const input = document.querySelector<HTMLInputElement>('[data-testid="board-reason-input"]')!;
		input.value = 'Needs the design';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		form.requestSubmit();
		await tick();
		flushSync();
		expect(col('blocked').textContent).toContain('Item 2');
		expect(col('blocked').textContent).toContain('Needs the design');
		expect(document.querySelector('[data-testid="board-reason-form"]')).toBeNull();
	});

	it('an item added in a column lands there', async () => {
		show();
		const input = col('todo').querySelector<HTMLInputElement>('[data-testid="board-add-input"]')!;
		input.value = 'Brand new';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		input.form!.requestSubmit();
		await tick();
		flushSync();
		expect(col('todo').textContent).toContain('Brand new');
	});

	it('sync events update a loaded board', () => {
		show();
		board.apply('board_item', { item: { ...item(1, 'done') } });
		flushSync();
		expect(col('done').textContent).toContain('Item 1');
		board.apply('board_item_deleted', { id: 'i1', board_id: 'b1' });
		flushSync();
		expect(document.body.textContent).not.toContain('Item 1');
	});
});
