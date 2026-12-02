import { describe, expect, it } from 'vitest';
import { highlightParts } from './messageSearch';

describe('highlightParts', () => {
	it('splits around matches', () => {
		expect(highlightParts('a Deploy b', [[2, 8]])).toEqual([
			{ text: 'a ', hit: false },
			{ text: 'Deploy', hit: true },
			{ text: ' b', hit: false }
		]);
	});
	it('handles match at the edges and several matches', () => {
		const p = highlightParts('xx yy', [[0, 2], [3, 5]]);
		expect(p.map((x) => x.hit)).toEqual([true, false, true]);
	});
	it('ignores bad offsets and returns the text whole', () => {
		expect(highlightParts('abc', [[5, 9], [2, 1]])).toEqual([{ text: 'abc', hit: false }]);
		expect(highlightParts('abc', undefined)).toEqual([{ text: 'abc', hit: false }]);
	});
	it('offsets are UTF-16 units', () => {
		const s = '😀 hi';
		expect(highlightParts(s, [[3, 5]])[1]).toEqual({ text: 'hi', hit: true });
	});
});
