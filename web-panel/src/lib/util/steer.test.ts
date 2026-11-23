import { describe, expect, it } from 'vitest';
import { clock, steerNote } from './steer';

const run = { started_at: 1_700_000_000_000, status: 'running' };
const at = 1_700_000_000_000 + 10_000;

describe('steerNote', () => {
	it('shows the local read time when read_at is set', () => {
		const iso = new Date(2026, 10, 23, 9, 5).toISOString();
		expect(steerNote({ task_id: 't', created_at: at, read_at: iso }, run, 'Aria')).toBe('Read by Aria · 09:05');
		expect(clock(iso)).toBe('09:05');
	});
	it('waits while the task runs and read_at is unset', () => {
		expect(steerNote({ task_id: 't', created_at: at }, run, 'Aria')).toBe('Waiting for Aria to read it');
	});
	it('says not read when the run ended without read_at', () => {
		expect(steerNote({ task_id: 't', created_at: at }, { ...run, status: 'done' }, 'Aria')).toBe(
			'Sent while Aria was working — not read before the run ended'
		);
	});
	it('no note for the message that started the run or one without a task', () => {
		expect(steerNote({ task_id: 't', created_at: 1_700_000_000_500 }, run, 'Aria')).toBeNull();
		expect(steerNote({ created_at: at }, undefined, 'Aria')).toBeNull();
	});
	it('read_at wins even without a task', () => {
		expect(steerNote({ created_at: at, read_at: new Date(2026, 0, 1, 14, 30).toISOString() }, undefined, 'A')).toBe('Read by A · 14:30');
	});
});
