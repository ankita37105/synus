import { describe, expect, it } from 'vitest';
import { adjacentBot, botOrder, isTypingTarget, matchShortcut, SHORTCUT_ROWS, WORKS_WHILE_TYPING, worksWhileTyping } from './shortcuts';

const ev = (key: string, o: Partial<Record<'ctrlKey' | 'metaKey' | 'shiftKey' | 'altKey', boolean>> = {}) => ({
	key,
	ctrlKey: false,
	metaKey: false,
	shiftKey: false,
	altKey: false,
	...o
});

describe('matchShortcut', () => {
	it('matches the palette on Ctrl or Cmd+K', () => {
		expect(matchShortcut(ev('k', { ctrlKey: true }))?.id).toBe('palette');
		expect(matchShortcut(ev('K', { metaKey: true }))?.id).toBe('palette');
	});
	it('tells new chat from new channel', () => {
		expect(matchShortcut(ev('n', { ctrlKey: true }))?.id).toBe('new-chat');
		expect(matchShortcut(ev('N', { ctrlKey: true, shiftKey: true }))?.id).toBe('new-channel');
	});
	it('jumps 1..9 but not 0', () => {
		expect(matchShortcut(ev('3', { ctrlKey: true }))).toEqual({ id: 'bot-jump', n: 3 });
		expect(matchShortcut(ev('0', { ctrlKey: true }))).toBeNull();
	});
	it('Alt+arrows cycle bots', () => {
		expect(matchShortcut(ev('ArrowUp', { altKey: true }))?.id).toBe('bot-prev');
		expect(matchShortcut(ev('ArrowDown', { altKey: true }))?.id).toBe('bot-next');
		expect(matchShortcut(ev('ArrowDown'))).toBeNull();
	});
	it('B, Shift+F and ?', () => {
		expect(matchShortcut(ev('b', { ctrlKey: true }))?.id).toBe('toggle-rail');
		expect(matchShortcut(ev('f', { ctrlKey: true, shiftKey: true }))?.id).toBe('search');
		expect(matchShortcut(ev('f', { ctrlKey: true }))).toBeNull();
		expect(matchShortcut(ev('?', { shiftKey: true }))?.id).toBe('help');
		expect(matchShortcut(ev('a'))).toBeNull();
	});
});

describe('Alt alternatives', () => {
	it('Alt+N, Alt+Shift+N and Alt+1..9', () => {
		expect(matchShortcut(ev('n', { altKey: true }))).toEqual({ id: 'new-chat', alt: true });
		expect(matchShortcut(ev('N', { altKey: true, shiftKey: true }))).toEqual({ id: 'new-channel', alt: true });
		expect(matchShortcut(ev('4', { altKey: true }))).toEqual({ id: 'bot-jump', n: 4, alt: true });
		expect(matchShortcut(ev('0', { altKey: true }))).toBeNull();
	});
	it('uses the physical key when Option makes key a dead key (macOS)', () => {
		expect(matchShortcut({ ...ev('Dead', { altKey: true }), code: 'KeyN' })?.id).toBe('new-chat');
		expect(matchShortcut({ ...ev('¡', { altKey: true }), code: 'Digit1' })).toEqual({ id: 'bot-jump', n: 1, alt: true });
	});
	it('ignores AltGr (Ctrl+Alt) so special characters still type', () => {
		expect(matchShortcut(ev('n', { altKey: true, ctrlKey: true }))).toBeNull();
		expect(matchShortcut(ev('2', { altKey: true, ctrlKey: true }))).toBeNull();
		expect(matchShortcut(ev('n', { altKey: true, metaKey: true }))).toBeNull();
	});
	it('are listed in the shortcuts sheet', () => {
		const flat = SHORTCUT_ROWS.map((r) => r.keys.join('+'));
		expect(flat).toContain('Alt+N');
		expect(flat).toContain('Alt+Shift+N');
		expect(flat).toContain('Alt+1 to 9');
	});
});

describe('while typing', () => {
	it('every modified shortcut works, only the bare ? does not', () => {
		expect(worksWhileTyping(matchShortcut(ev('?', { shiftKey: true }))!)).toBe(false);
		for (const e of [ev('n', { ctrlKey: true }), ev('b', { metaKey: true }), ev('2', { ctrlKey: true }), ev('ArrowUp', { altKey: true }), ev('f', { ctrlKey: true, shiftKey: true }), ev('/', { ctrlKey: true })]) {
			expect(worksWhileTyping(matchShortcut(e)!)).toBe(true);
		}
		expect(WORKS_WHILE_TYPING).not.toContain('help');
		expect(WORKS_WHILE_TYPING).toContain('new-chat');
	});
});

describe('isTypingTarget', () => {
	it('is true for fields, false for buttons', () => {
		expect(isTypingTarget(document.createElement('textarea'))).toBe(true);
		expect(isTypingTarget(document.createElement('input'))).toBe(true);
		const cb = document.createElement('input');
		cb.type = 'checkbox';
		expect(isTypingTarget(cb)).toBe(false);
		expect(isTypingTarget(document.createElement('button'))).toBe(false);
		expect(isTypingTarget(null)).toBe(false);
	});
});

describe('bot order', () => {
	const bs = [{ id: 'a' }, { id: 'b', pinned: true }, { id: 'c' }];
	it('puts pinned first', () => expect(botOrder(bs).map((b) => b.id)).toEqual(['b', 'a', 'c']));
	it('wraps', () => {
		expect(adjacentBot(['a', 'b', 'c'], 'c', 1)).toBe('a');
		expect(adjacentBot(['a', 'b', 'c'], 'a', -1)).toBe('c');
		expect(adjacentBot(['a', 'b'], null, 1)).toBe('a');
		expect(adjacentBot([], 'a', 1)).toBeNull();
	});
});
