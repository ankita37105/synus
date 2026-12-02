import { describe, expect, it } from 'vitest';
import { rankItems, scoreItem, stepIndex, type PaletteItem } from './paletteRank';

const mk = (id: string, label: string, group: PaletteItem['group'] = 'bot', extra: Partial<PaletteItem> = {}): PaletteItem => ({
	id,
	group,
	label,
	...extra
});

describe('rankItems', () => {
	const items = [
		mk('a', 'Settings', 'action'),
		mk('b', 'New bot', 'action', { keywords: 'create' }),
		mk('c', 'Research bot', 'bot'),
		mk('d', 'Bot builder', 'bot'),
		mk('e', 'Weekly notes', 'chat', { hint: 'Research bot' })
	];
	it('empty query keeps group order', () => {
		expect(rankItems(items, '').map((i) => i.id)).toEqual(['a', 'b', 'c', 'd', 'e']);
	});
	it('prefix beats word-prefix', () => {
		const ids = rankItems(items, 'bot').map((i) => i.id);
		expect(ids[0]).toBe('d');
		expect(ids).toContain('c');
	});
	it('every token must match', () => {
		expect(rankItems(items, 'new nothing')).toEqual([]);
		expect(rankItems(items, 'new bot').map((i) => i.id)[0]).toBe('b');
	});
	it('matches keywords and hints', () => {
		expect(rankItems(items, 'create').map((i) => i.id)).toEqual(['b']);
		expect(rankItems(items, 'weekly research').map((i) => i.id)).toEqual(['e']);
	});
	it('is case insensitive and matches letters in order', () => {
		expect(rankItems(items, 'SETT')[0]?.id).toBe('a');
		expect(rankItems(items, 'nb')[0]?.id).toBe('b');
	});
	it('does not choke on regex characters', () => {
		expect(rankItems(items, '(')).toEqual([]);
		expect(scoreItem('a+b', mk('x', 'a+b'))).toBeGreaterThan(0);
	});
	it('caps empty-query chats and honours order', () => {
		const chats = Array.from({ length: 20 }, (_, i) => mk(`c${i}`, `Chat ${i}`, 'chat', { order: 20 - i }));
		const out = rankItems(chats, '');
		expect(out).toHaveLength(6);
		expect(out[0]?.id).toBe('c19');
	});
});

describe('stepIndex', () => {
	it('wraps and starts at an end', () => {
		expect(stepIndex(-1, 3, 1)).toBe(0);
		expect(stepIndex(-1, 3, -1)).toBe(2);
		expect(stepIndex(2, 3, 1)).toBe(0);
		expect(stepIndex(0, 3, -1)).toBe(2);
		expect(stepIndex(0, 0, 1)).toBe(-1);
	});
});
