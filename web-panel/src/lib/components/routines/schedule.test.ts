import { describe, expect, it } from 'vitest';
import {
	awaitingEnable,
	cronToDraft,
	daysText,
	draftError,
	draftToSchedules,
	formatTime,
	joinList,
	latestRun,
	newDraft,
	ordinal,
	schedulesText,
	schedulesToDrafts,
	validateCron
} from './schedule';
import type { Routine } from '$lib/bots/types';

const TZ = 'Europe/London';
const s = (cron: string, tz = TZ) => ({ cron, tz });

describe('text helpers', () => {
	it('formats 12h times', () => {
		expect(formatTime(0, 0)).toBe('12:00 AM');
		expect(formatTime(9, 5)).toBe('9:05 AM');
		expect(formatTime(12, 30)).toBe('12:30 PM');
		expect(formatTime(17, 15)).toBe('5:15 PM');
	});
	it('joins lists', () => {
		expect(joinList(['a'])).toBe('a');
		expect(joinList(['a', 'b'])).toBe('a and b');
		expect(joinList(['a', 'b', 'c'])).toBe('a, b and c');
	});
	it('ordinals', () => {
		expect([1, 2, 3, 4, 11, 12, 13, 21, 22, 31].map(ordinal)).toEqual([
			'1st', '2nd', '3rd', '4th', '11th', '12th', '13th', '21st', '22nd', '31st'
		]);
	});
	it('names day sets', () => {
		expect(daysText([1, 2, 3, 4, 5])).toBe('Weekdays');
		expect(daysText([0, 6])).toBe('Weekends');
		expect(daysText([5])).toBe('Every Friday');
		expect(daysText([5, 1, 3])).toBe('Every Mon, Wed and Fri');
		expect(daysText([0, 1, 2, 3, 4, 5, 6])).toBe('Every day');
		expect(daysText([7])).toBe('Every Sunday');
	});
});

describe('schedulesText', () => {
	it('describes single schedules', () => {
		expect(schedulesText([s('0 9 * * 1-5')], TZ)).toBe('Weekdays at 9:00 AM');
		expect(schedulesText([s('0 10 * * 5')], TZ)).toBe('Every Friday at 10:00 AM');
		expect(schedulesText([s('30 8 1 * *')], TZ)).toBe('Monthly on the 1st at 8:30 AM');
		expect(schedulesText([s('0 */2 * * *')], TZ)).toBe('Every 2 hours');
		expect(schedulesText([s('0 * * * *')], TZ)).toBe('Every hour');
		expect(schedulesText([s('0 9 1-7 * 1')], TZ)).toBe('Custom: 0 9 1-7 * 1');
	});
	it('combines times in one cron and across crons', () => {
		expect(schedulesText([s('15 9,13,17 * * *')], TZ)).toBe('Every day at 9:15 AM, 1:15 PM and 5:15 PM');
		expect(schedulesText([s('15 17 * * *'), s('15 9 * * *'), s('15 13 * * *')], TZ)).toBe(
			'Every day at 9:15 AM, 1:15 PM and 5:15 PM'
		);
	});
	it('keeps different patterns apart', () => {
		expect(schedulesText([s('0 9 * * 1-5'), s('0 11 * * 0,6')], TZ)).toBe(
			'Weekdays at 9:00 AM; Weekends at 11:00 AM'
		);
	});
	it('names a timezone that differs from the viewer', () => {
		expect(schedulesText([s('0 9 * * *', 'America/New_York')], TZ)).toBe('Every day at 9:00 AM (America/New York)');
	});
	it('handles empty lists', () => {
		expect(schedulesText([], TZ)).toBe('No schedule yet');
	});
});

describe('cron <-> draft', () => {
	it('reads presets back', () => {
		expect(cronToDraft(s('0 9 * * *')).preset).toBe('daily');
		expect(cronToDraft(s('0 9 * * 1-5')).preset).toBe('weekdays');
		expect(cronToDraft(s('0 9 * * 1,2,3,4,5')).preset).toBe('weekdays');
		const w = cronToDraft(s('0 9 * * 1,3'));
		expect([w.preset, w.days]).toEqual(['weekly', [1, 3]]);
		const m = cronToDraft(s('0 9 15 * *'));
		expect([m.preset, m.monthDay]).toEqual(['monthly', 15]);
		const h = cronToDraft(s('0 */4 * * *'));
		expect([h.preset, h.everyHours]).toEqual(['hours', 4]);
		expect(cronToDraft(s('*/5 * * * *')).preset).toBe('custom');
		expect(cronToDraft(s('nonsense')).preset).toBe('custom');
		expect(cronToDraft({ cron: '0 9 * * *' }, 'Asia/Tokyo').tz).toBe('Asia/Tokyo');
	});
	it('writes crons, grouping times by minute', () => {
		const d = { ...newDraft(TZ), times: ['17:15', '09:15', '13:15', '08:00'] };
		expect(draftToSchedules(d).map((x) => x.cron)).toEqual(['0 8 * * *', '15 9,13,17 * * *']);
		expect(draftToSchedules({ ...d, preset: 'weekdays', times: ['09:00'] })[0]!.cron).toBe('0 9 * * 1-5');
		expect(draftToSchedules({ ...d, preset: 'weekly', times: ['09:00'], days: [5, 1] })[0]!.cron).toBe('0 9 * * 1,5');
		expect(draftToSchedules({ ...d, preset: 'monthly', times: ['09:00'], monthDay: 3 })[0]!.cron).toBe('0 9 3 * *');
		expect(draftToSchedules({ ...d, preset: 'hours', everyHours: 6 })[0]!.cron).toBe('0 */6 * * *');
		expect(draftToSchedules({ ...d, preset: 'hours', everyHours: 1 })[0]!.cron).toBe('0 * * * *');
		expect(draftToSchedules({ ...d, preset: 'custom', custom: ' 0  9 * * 1 ' })[0]!.cron).toBe('0 9 * * 1');
		expect(draftToSchedules(d)[0]!.tz).toBe(TZ);
	});
	it('round-trips and merges rows that differ only by time', () => {
		const rows = schedulesToDrafts([s('15 9 * * *'), s('15 13 * * *'), s('0 9 * * 1-5')], TZ);
		expect(rows).toHaveLength(2);
		expect(rows[0]!.times).toEqual(['09:15', '13:15']);
		expect(rows[1]!.preset).toBe('weekdays');
		expect(draftToSchedules(rows[0]!).map((x) => x.cron)).toEqual(['15 9,13 * * *']);
	});
});

describe('validation', () => {
	it('accepts good crons', () => {
		for (const c of ['0 9 * * 1-5', '*/15 * * * *', '0 0 1 1 *', '5,10 0-6/2 * * 7']) expect(validateCron(c)).toBeNull();
	});
	it('explains bad crons', () => {
		expect(validateCron('')).toMatch(/Enter a cron/);
		expect(validateCron('0 9 * *')).toMatch(/5 fields/);
		expect(validateCron('0 25 * * *')).toMatch(/hour “25” is out of range/);
		expect(validateCron('0 9 * * MON')).toMatch(/weekday field/);
		expect(validateCron('0 9-5 * * *')).toMatch(/backwards/);
		expect(validateCron('*/0 * * * *')).toMatch(/step/);
	});
	it('checks picker rows', () => {
		expect(draftError(newDraft(TZ))).toBeNull();
		expect(draftError({ ...newDraft(TZ), times: [] })).toMatch(/time/);
		expect(draftError({ ...newDraft(TZ), preset: 'weekly', days: [] })).toMatch(/day/);
		expect(draftError({ ...newDraft(TZ), preset: 'monthly', monthDay: 40 })).toMatch(/1 to 31/);
		expect(draftError({ ...newDraft(TZ), preset: 'custom', custom: 'x' })).toMatch(/5 fields/);
	});
});

describe('runs', () => {
	const base: Routine = {
		id: 'r', botId: 'b', name: 'n', instruction: 'i', schedules: [], enabled: false, createdBy: 'bot'
	};
	it('finds the newest run', () => {
		const runs = [
			{ id: '1', at: '2026-11-20T09:00:00Z', outcome: 'quiet' as const },
			{ id: '2', at: '2026-11-22T09:00:00Z', outcome: 'failed' as const },
			{ id: '3', at: '2026-11-21T09:00:00Z', outcome: 'posted' as const }
		];
		expect(latestRun(runs)?.id).toBe('2');
		expect(latestRun([])).toBeUndefined();
	});
	it('flags bot-made routines waiting to be enabled', () => {
		expect(awaitingEnable(base)).toBe(true);
		expect(awaitingEnable({ ...base, runs: [{ id: 't', at: '2026-11-20T09:00:00Z', outcome: 'quiet', kind: 'test' }] })).toBe(true);
		expect(awaitingEnable({ ...base, runs: [{ id: 's', at: '2026-11-20T09:00:00Z', outcome: 'quiet' }] })).toBe(false);
		expect(awaitingEnable({ ...base, enabled: true })).toBe(false);
		expect(awaitingEnable({ ...base, createdBy: 'user' })).toBe(false);
	});
});
