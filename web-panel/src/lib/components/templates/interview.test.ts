import { describe, expect, it } from 'vitest';
import { instructionsPreview, parseApps, proposalDetail, suggestName, toProposeBody, whenText } from './interview';

describe('whenText', () => {
	it('maps picks to the text the hub reads', () => {
		expect(whenText('ask')).toBe('On request');
		expect(whenText('morning')).toBe('Every morning');
		expect(whenText('weekday')).toBe('Every weekday');
		expect(whenText('weekly')).toBe('Once a week');
		expect(whenText('text', ' on the 1st of the month ')).toBe('on the 1st of the month');
	});
});

describe('parseApps', () => {
	it('splits on commas, "and" and ampersands', () => {
		expect(parseApps('Slack, Notion and Linear & Jira')).toEqual(['Slack', 'Notion', 'Linear', 'Jira']);
		expect(parseApps('  ')).toEqual([]);
	});
});

describe('suggestName', () => {
	it('keeps a few meaningful words', () => {
		expect(suggestName('Watch my GitHub releases and tell me')).toBe('Watch GitHub Releases');
		expect(suggestName('!!!')).toBe('New bot');
		expect(suggestName('a'.repeat(80)).length).toBeLessThanOrEqual(40);
	});
});

describe('toProposeBody', () => {
	it('leaves out empty answers', () => {
		expect(toProposeBody({ job: ' triage mail ', when: '', apps: [], name: '' })).toEqual({ job: 'triage mail' });
		expect(toProposeBody({ job: 'x', when: 'Every morning', apps: ['Gmail'], name: 'Mail Bot' })).toEqual({
			job: 'x',
			when: 'Every morning',
			apps: ['Gmail'],
			name: 'Mail Bot'
		});
	});
});

describe('proposal text', () => {
	it('truncates the instruction preview', () => {
		expect(instructionsPreview('short')).toBe('short');
		expect(instructionsPreview('x'.repeat(400), 10)).toBe('xxxxxxxxxx…');
	});
	it('lists routines as off and apps', () => {
		const d = proposalDetail(
			{
				format: 'synus.bot/v1',
				name: 'Mail Bot',
				look: { shape: 'orb', color: 2 },
				instructions: 'Do mail.',
				routines: [{ name: 'Morning', prompt: 'p', cron: '0 8 * * *', when: 'Every day at 8:00', quiet: false }]
			},
			['Gmail']
		);
		expect(d).toContain('Name: Mail Bot');
		expect(d).toContain('- Morning: Every day at 8:00 (off until you turn it on)');
		expect(d).toContain('Apps: Gmail');
	});
});
