// Findings-first view helpers (TaskBlock + FindingsCard module exports).
import { describe, expect, it } from 'vitest';
import { keyPoints } from '../../src/lib/components/FindingsCard.svelte';
import { activity, minutes, missionCycle, reportText } from '../../src/lib/components/TaskBlock.svelte';

describe('keyPoints', () => {
	it('takes bullet lines, strips markdown, skips code and checkboxes', () => {
		const md = [
			'# Report',
			'- **Prices** rose [10%](https://x.test)',
			'```',
			'- not a point',
			'```',
			'1. Second `point`',
			'- [ ]',
			'* third',
			'+ fourth',
			'- fifth'
		].join('\n');
		expect(keyPoints(md)).toEqual(['Prices rose 10%', 'Second point', 'third', 'fourth']);
		expect(keyPoints(md, 2)).toHaveLength(2);
		expect(keyPoints(undefined)).toEqual([]);
		expect(keyPoints('plain text only')).toEqual([]);
	});
	it('keeps points short', () => {
		const [p] = keyPoints(`- ${'a'.repeat(300)}`);
		expect(p!.length).toBe(160);
		expect(p!.endsWith('…')).toBe(true);
	});
});

describe('TaskBlock helpers', () => {
	it('reads mission cycle titles', () => {
		expect(missionCycle('Mission · cycle 7')).toBe(7);
		expect(missionCycle('Fix the login bug')).toBeNull();
		expect(missionCycle(undefined)).toBeNull();
	});
	it('shows elapsed time at minute granularity', () => {
		expect(minutes(30_000)).toBe('');
		expect(minutes(4 * 60_000)).toBe('4 min');
		expect(minutes(65 * 60_000)).toBe('1h 5m');
	});
	it('flattens a report to one short paragraph', () => {
		expect(reportText('## Done\n- Wrote **a.md**\n- See [docs](https://x.test)')).toBe('Wrote a.md - See docs');
		expect(reportText('x'.repeat(400), 10)).toHaveLength(10);
	});
	it('describes the live activity', () => {
		expect(activity(null, 'web_search', 'anything')).toBe('searching the web');
		expect(activity({ label: 'Opened', sub: 'report.md' }, 'read_file', '')).toBe('opened report.md');
		expect(activity(null, undefined, 'Thinking')).toBe('thinking');
	});
});
