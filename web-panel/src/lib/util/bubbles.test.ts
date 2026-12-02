import { describe, expect, it } from 'vitest';
import { splitBubbles } from './bubbles';
import { stampLabel, stampsFor } from './timeLabel';

describe('splitBubbles', () => {
	it('splits short plain paragraphs', () => {
		expect(splitBubbles("You're good.\n\nI'll look at the PRs.")).toEqual(["You're good.", "I'll look at the PRs."]);
	});
	it('keeps one paragraph, code, lists and long text whole', () => {
		expect(splitBubbles('one line')).toEqual(['one line']);
		expect(splitBubbles('a\n\n```js\nx\n```')).toHaveLength(1);
		expect(splitBubbles('a\n\n- one\n- two')).toHaveLength(1);
		expect(splitBubbles('a'.repeat(400) + '\n\nb')).toHaveLength(1);
	});
});

describe('stamps', () => {
	const now = new Date(2026, 11, 2, 15, 0).getTime();
	it('labels today, yesterday and weekdays', () => {
		expect(stampLabel(new Date(2026, 11, 2, 13, 55).getTime(), now)).toMatch(/^Today /);
		expect(stampLabel(new Date(2026, 11, 1, 23, 13).getTime(), now)).toMatch(/^Yesterday /);
		expect(stampLabel(new Date(2026, 10, 28, 23, 13).getTime(), now)).toMatch(/^Saturday /);
	});
	it('stamps the first row and gaps over 15 minutes only', () => {
		const t = new Date(2026, 11, 2, 13, 0).getTime();
		const m = stampsFor([t, t + 60_000, t + 20 * 60_000, 0, t + 21 * 60_000], now);
		expect([...m.keys()]).toEqual([0, 2]);
	});
});
