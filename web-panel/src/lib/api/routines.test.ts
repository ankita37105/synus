import { describe, expect, it } from 'vitest';
import { compact, iso, mapRoutine, mapRun, mapTrigger, mapUsage, routineBody, routineMeta, usageText } from './routines';
import { mergeRun, routineEvent } from '../state/routines.svelte';

describe('routine mapping', () => {
	it('maps snake_case routines, runs and nulls', () => {
		const r = mapRoutine({
			id: 'r1',
			bot_id: 'b1',
			name: 'N',
			instruction: 'I',
			schedules: [{ cron: '0 9 * * *', tz: 'UTC' }, { cron: '5 * * * *' }],
			enabled: true,
			created_by: 'bot',
			next_run_at: '2026-11-24T09:00:00Z',
			last_run_at: null,
			thread_id: 't',
			legacy_job_id: 'j',
			runs: [{ id: 'a', routine_id: 'r1', state: 'done', outcome: 'posted', started_at: 1_700_000_000_000, task_id: 'tk' }]
		});
		expect(r.botId).toBe('b1');
		expect(r.createdBy).toBe('bot');
		expect(r.schedules).toEqual([{ cron: '0 9 * * *', tz: 'UTC' }, { cron: '5 * * * *' }]);
		expect(r.nextRunAt).toBe('2026-11-24T09:00:00.000Z');
		expect(r.lastRunAt).toBeUndefined();
		expect(r.legacyJobId).toBe('j');
		expect(r.quiet).toBeUndefined();
		expect(r.runs?.[0]).toMatchObject({ id: 'a', outcome: 'posted', taskId: 'tk' });
	});
	it('a running run has outcome running; empty outcome while running', () => {
		expect(mapRun({ id: 'x', routine_id: 'r', state: 'running', outcome: '', started_at: '2026-01-01T00:00:00Z' }).outcome).toBe('running');
		expect(mapRun({ id: 'x', routine_id: 'r', outcome: 'quiet', started_at: '2026-01-01T00:00:00Z' }).state).toBe('done');
	});
	it('maps triggers', () => {
		expect(mapTrigger({ id: 't', routine_id: 'r', name: 'GH', token_hint: 'ab12', has_secret: true, per_hour: 10 })).toMatchObject({
			tokenHint: 'ab12',
			hasSecret: true,
			enabled: true,
			perHour: 10
		});
	});
	it('routineBody trims and only sends quiet when known', () => {
		const base = { name: ' A ', instruction: ' do ', schedules: [{ cron: ' 0 9 * * * ', tz: 'UTC' }], enabled: true };
		expect(routineBody(base)).toEqual({ name: 'A', instruction: 'do', schedules: [{ cron: '0 9 * * *', tz: 'UTC' }], enabled: true });
		expect(routineBody({ ...base, quiet: false }).quiet).toBe(false);
	});
	it('iso handles junk', () => {
		expect(iso(0)).toBeUndefined();
		expect(iso('nope')).toBeUndefined();
	});
});

describe('usage helpers', () => {
	it('compact', () => {
		expect([compact(0), compact(999), compact(1234), compact(340_000), compact(2_500_000)]).toEqual(['0', '999', '1.2k', '340k', '2.5M']);
	});
	it('usageText', () => {
		const u = mapUsage({ days: [], total: { requests: 1234, tokens_in: 300_000, tokens_out: 40_000 } });
		expect(usageText(u)).toBe('1.2k requests · 340k tokens this week');
		expect(usageText(mapUsage({ days: [] }))).toBe('');
		expect(usageText(null)).toBe('');
	});
	it('total falls back to the sum of days', () => {
		const u = mapUsage({ days: [{ day: 'a', requests: 2, tokens_in: 5, tokens_out: 1 }, { day: 'b', requests: 3, tokens_in: 5, tokens_out: 1 }] });
		expect(u.total).toEqual({ requests: 5, tokensIn: 10, tokensOut: 2 });
	});
});

describe('system line meta and live events', () => {
	it('routineMeta accepts only routine lines with an id', () => {
		expect(routineMeta({ type: 'routine_created', routine_id: 'r' })?.routine_id).toBe('r');
		expect(routineMeta({ type: 'messaged' })).toBeNull();
		expect(routineMeta({ type: 'routine_ran' })).toBeNull();
		expect(routineMeta(undefined)).toBeNull();
	});
	it('routineEvent maps the three kinds', () => {
		const run = { id: 'u', routine_id: 'r', state: 'running' as const, started_at: '2026-01-01T00:00:00Z' };
		expect(routineEvent({ kind: 'routine_deleted', payload: { id: 'r' } })).toEqual({ kind: 'deleted', id: 'r' });
		expect(routineEvent({ kind: 'routine_run', payload: { run } })).toMatchObject({ kind: 'run', routineId: 'r' });
		const u = routineEvent({ kind: 'routine_updated', payload: { routine: { id: 'r', bot_id: 'b', name: 'n', instruction: 'i', enabled: false } } });
		expect(u).toMatchObject({ kind: 'updated', routine: { id: 'r', enabled: false } });
		expect(routineEvent({ kind: 'routine_run', payload: null })).toBeNull();
	});
	it('mergeRun replaces by id and sorts newest first', () => {
		const a = mapRun({ id: 'a', routine_id: 'r', state: 'running', started_at: '2026-01-01T00:00:00Z' });
		const b = mapRun({ id: 'b', routine_id: 'r', state: 'done', outcome: 'quiet', started_at: '2026-01-02T00:00:00Z' });
		const done = { ...a, outcome: 'posted' as const, state: 'done' as const };
		const list = mergeRun(mergeRun([a], b), done);
		expect(list.map((x) => x.id)).toEqual(['b', 'a']);
		expect(list[1]!.outcome).toBe('posted');
	});
});
