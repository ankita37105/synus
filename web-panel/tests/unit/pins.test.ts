import { beforeEach, describe, expect, it } from 'vitest';
import { PINS_KEY, pins } from '$lib/state/pins.svelte';

const stored = () => JSON.parse(localStorage.getItem(PINS_KEY) ?? '{}') as Record<string, string>;

beforeEach(() => {
	localStorage.clear();
	pins.init();
});

describe('pin store with several tabs', () => {
	it('pins and unpins', () => {
		pins.pin('n1', 'KEY1');
		expect(stored()).toEqual({ n1: 'KEY1' });
		pins.unpin('n1');
		expect(stored()).toEqual({});
	});

	it('a pin another tab revoked does not come back from this tab (stale copy)', () => {
		pins.pin('a', 'KEY-A');
		pins.pin('b', 'KEY-B');
		// another tab revokes "a" (this tab's in-memory map still has it)
		localStorage.setItem(PINS_KEY, JSON.stringify({ b: 'KEY-B' }));
		expect(pins.map).toHaveProperty('a');

		pins.pin('c', 'KEY-C');
		expect(stored()).toEqual({ b: 'KEY-B', c: 'KEY-C' }); // no "a"
		expect(pins.map).toEqual({ b: 'KEY-B', c: 'KEY-C' });
	});

	it('a pin another tab added is not dropped by an unpin here', () => {
		pins.pin('a', 'KEY-A');
		localStorage.setItem(PINS_KEY, JSON.stringify({ a: 'KEY-A', z: 'KEY-Z' }));
		pins.unpin('a');
		expect(stored()).toEqual({ z: 'KEY-Z' });
	});

	it('follows the storage event from another tab', () => {
		pins.pin('a', 'KEY-A');
		localStorage.setItem(PINS_KEY, JSON.stringify({ q: 'KEY-Q' }));
		window.dispatchEvent(new StorageEvent('storage', { key: PINS_KEY }));
		expect(pins.map).toEqual({ q: 'KEY-Q' });
		// storage cleared in another tab
		localStorage.clear();
		window.dispatchEvent(new StorageEvent('storage', { key: null }));
		expect(pins.map).toEqual({});
	});

	it('ignores storage events for other keys', () => {
		pins.pin('a', 'KEY-A');
		localStorage.setItem('other', 'x');
		window.dispatchEvent(new StorageEvent('storage', { key: 'other' }));
		expect(pins.map).toEqual({ a: 'KEY-A' });
	});
});
