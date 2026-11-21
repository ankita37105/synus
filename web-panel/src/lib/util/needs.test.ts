import { describe, expect, it } from 'vitest';
import { needConnector } from './needs';
import { wakeText } from '$lib/components/MissionBar.svelte';

describe('needConnector', () => {
	it('finds a named connector', () => {
		expect(needConnector('Connect Gmail so I can read the invoices')).toBe('Gmail');
		expect(needConnector('access to google drive')).toBe('Google Drive');
	});
	it('ignores secrets and plain asks', () => {
		expect(needConnector('A GitHub token with repo access')).toBe('');
		expect(needConnector('Which city should the report cover?')).toBe('');
		expect(needConnector('')).toBe('');
		expect(needConnector('Slackware install media')).toBe('');
	});
});

describe('wakeText', () => {
	const now = new Date(2026, 10, 21, 10, 0, 0).getTime();
	it('has no seconds countdown', () => {
		expect(wakeText({ state: 'active', next_wake_at: now + 40_000 }, now)).toBe('next run soon');
		expect(wakeText({ state: 'active', next_wake_at: now + 2 * 3600_000 }, now)).toMatch(/^next run at \d/);
		expect(wakeText({ state: 'active', next_wake_at: now + 24 * 3600_000 }, now)).toMatch(/^next run tomorrow at /);
		expect(wakeText({ state: 'paused', next_wake_at: now + 60_000 }, now)).toBe('');
	});
});
