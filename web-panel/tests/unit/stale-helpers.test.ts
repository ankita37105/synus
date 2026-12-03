import { describe, expect, it } from 'vitest';
import { isHelperVisible, STALE_FAILED_MS } from '../../src/lib/util/staleHelpers';

const NOW = 1_800_000_000_000;
const H = 60 * 60 * 1000;

describe('isHelperVisible', () => {
	it('keeps non-failed helpers whatever their age', () => {
		expect(isHelperVisible({ status: 'running', ended_at: NOW - 100 * H }, true, NOW)).toBe(true);
		expect(isHelperVisible({ status: 'waiting', ended_at: null }, false, NOW)).toBe(true);
	});
	it('keeps a recently failed helper (ms)', () => {
		expect(isHelperVisible({ status: 'failed', ended_at: NOW - 2 * H }, false, NOW)).toBe(true);
	});
	it('hides a failed helper older than 12 hours', () => {
		expect(isHelperVisible({ status: 'failed', ended_at: NOW - 13 * H }, false, NOW)).toBe(false);
		expect(isHelperVisible({ status: 'failed', ended_at: NOW - 7 * 24 * H }, true, NOW)).toBe(false);
	});
	it('is inclusive at exactly 12 hours', () => {
		expect(isHelperVisible({ status: 'failed', ended_at: NOW - STALE_FAILED_MS }, false, NOW)).toBe(true);
	});
	it('handles seconds and date strings', () => {
		expect(isHelperVisible({ status: 'failed', ended_at: (NOW - 2 * H) / 1000 }, false, NOW)).toBe(true);
		expect(isHelperVisible({ status: 'failed', ended_at: (NOW - 20 * H) / 1000 }, false, NOW)).toBe(false);
		expect(isHelperVisible({ status: 'failed', ended_at: new Date(NOW - 20 * H).toISOString() }, false, NOW)).toBe(false);
	});
	it('missing end time: shown only while the task is running', () => {
		expect(isHelperVisible({ status: 'failed', ended_at: null }, true, NOW)).toBe(true);
		expect(isHelperVisible({ status: 'failed', ended_at: null }, false, NOW)).toBe(false);
		expect(isHelperVisible({ status: 'failed' }, false, NOW)).toBe(false);
		expect(isHelperVisible({ status: 'failed', ended_at: 0 }, false, NOW)).toBe(false);
	});
});
