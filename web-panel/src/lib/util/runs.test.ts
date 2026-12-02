import { describe, expect, it } from 'vitest';
import { mentionsEveryone, runFlags, workingLabel } from './runs';

describe('runFlags', () => {
	it('marks first and last of consecutive same-bot answers', () => {
		const f = runFlags([{ key: null }, { key: 'a' }, { key: 'a' }, { key: 'b' }, { key: null }, { key: 'b' }]);
		expect(f).toEqual([
			null,
			{ first: true, last: false },
			{ first: false, last: true },
			{ first: true, last: true },
			null,
			{ first: true, last: true }
		]);
	});
});

describe('mentionsEveryone', () => {
	it('matches @everyone and @all only as a mention', () => {
		expect(mentionsEveryone('@everyone status?')).toBe(true);
		expect(mentionsEveryone('hey @All please')).toBe(true);
		expect(mentionsEveryone('mail a@all.com')).toBe(false);
		expect(mentionsEveryone('@allan hi')).toBe(false);
	});
});

describe('workingLabel', () => {
	it('words one, two and three names', () => {
		expect(workingLabel([])).toBe('');
		expect(workingLabel(['Atlas'])).toBe('Atlas is working…');
		expect(workingLabel(['Atlas', 'Maya'])).toBe('Atlas and Maya are working…');
		expect(workingLabel(['Atlas', 'Maya', 'Kit'])).toBe('Atlas, Maya and Kit are working…');
	});
});
