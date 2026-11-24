import { describe, expect, it } from 'vitest';
import { activeMention, insertMention, mentionHandle, mentionScore, rankBots } from './mentions';

const bots = [
	{ name: 'Rankem Engineer', label: 'Engineering' },
	{ name: 'Analytics Agent', label: 'Growth' },
	{ name: 'Gus', label: 'Chief of staff' },
	{ name: 'Brand Writer', label: 'Marketing' },
	{ name: 'Iris', label: 'Analytics' },
	{ name: 'Zoë', label: undefined }
];
const names = (q: string) => rankBots(bots, q).map((b) => b.name);

describe('rankBots', () => {
	it('lists everyone in order for an empty query', () => {
		expect(names('')).toEqual(bots.map((b) => b.name));
	});
	it('puts a name prefix before a word start before a label before contains', () => {
		// "an": Analytics Agent (prefix) > Iris (label "Analytics" prefix) > Rankem (contains "an") > Brand (contains)
		expect(names('an')).toEqual(['Analytics Agent', 'Iris', 'Rankem Engineer', 'Brand Writer']);
		// "eng": Rankem Engineer (word start in name) before nothing else
		expect(names('eng')).toEqual(['Rankem Engineer']);
		// "writer" is a word start, "rite" only contained
		expect(mentionScore(bots[3], 'writer')).toBe(1);
		expect(mentionScore(bots[3], 'rite')).toBe(3);
	});
	it('is case and accent insensitive and matches the name without spaces', () => {
		expect(names('GUS')).toEqual(['Gus']);
		expect(names('zoe')).toEqual(['Zoë']);
		expect(names('analyticsa')).toEqual(['Analytics Agent']);
	});
	it('returns nothing for no match and respects the limit', () => {
		expect(names('qqq')).toEqual([]);
		expect(rankBots(bots, '', 2)).toHaveLength(2);
	});
	it('keeps the caller order on ties', () => {
		expect(names('a').slice(0, 1)).toEqual(['Analytics Agent']);
	});
});

describe('activeMention', () => {
	it('finds the token at the caret', () => {
		expect(activeMention('@', 1)).toEqual({ start: 0, query: '' });
		expect(activeMention('hi @gu', 6)).toEqual({ start: 3, query: 'gu' });
		expect(activeMention('hi @gus and', 6)).toEqual({ start: 3, query: 'gu' });
		expect(activeMention('(@iris', 6)).toEqual({ start: 1, query: 'iris' });
		expect(activeMention('line\n@x', 7)).toEqual({ start: 5, query: 'x' });
	});
	it('ignores emails, finished tokens and plain text', () => {
		expect(activeMention('me@mail.com', 11)).toBeNull();
		expect(activeMention('@gus ', 5)).toBeNull();
		expect(activeMention('hello', 5)).toBeNull();
		expect(activeMention('', 0)).toBeNull();
	});
	it('clamps the caret and gives up on very long tokens', () => {
		expect(activeMention('@ab', 99)).toEqual({ start: 0, query: 'ab' });
		expect(activeMention('@' + 'a'.repeat(60), 61)).toBeNull();
	});
});

describe('insertMention', () => {
	it('replaces the token and adds a space', () => {
		expect(insertMention('hi @gu', 3, 6, 'Gus')).toEqual({ text: 'hi @Gus ', caret: 8 });
	});
	it('eats the rest of the word after the caret and reuses a following space', () => {
		expect(insertMention('hi @gxx there', 3, 5, 'Gus')).toEqual({ text: 'hi @Gus there', caret: 8 });
	});
	it('works with a multi-word handle', () => {
		const h = mentionHandle({ name: '  Analytics   Agent ' });
		expect(h).toBe('Analytics Agent');
		const r = insertMention('@an', 0, 3, h);
		expect(r.text).toBe('@Analytics Agent ');
		expect(r.caret).toBe(r.text.length);
		expect(activeMention(r.text, r.caret)).toBeNull();
	});
});
