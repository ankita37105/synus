import { describe, expect, it } from 'vitest';
import { COLORS, SHAPES, colorFromId, colorName, colorVar, lookFromAvatar, nearestColor } from './look';

describe('nearestColor', () => {
	it.each([
		['#2f7bff', 'sky'],
		['#8b5cf6', 'iris'],
		['#ec4899', 'rose'],
		['#f97316', 'ember'],
		['#eab308', 'amber'],
		['#22c55e', 'moss'],
		['#14b8a6', 'teal'],
		['#a1a1a1', 'stone']
	])('maps legacy %s to %s', (hex, name) => {
		expect(colorName(nearestColor(hex))).toBe(name);
	});

	it('maps every palette ref to itself', () => {
		for (const c of COLORS) expect(nearestColor(c.ref)).toBe(c.index);
	});

	it('accepts short hex, no hash and upper case', () => {
		expect(nearestColor('fa7500')).toBe(1);
		expect(nearestColor('#FA7500')).toBe(1);
		expect(nearestColor('#888')).toBe(10);
	});

	it('falls back to sky for junk', () => {
		expect(nearestColor('')).toBe(6);
		expect(nearestColor('red')).toBe(6);
		expect(nearestColor(undefined as unknown as string)).toBe(6);
	});
});

describe('lookFromAvatar', () => {
	it('keeps the shape and maps the colour', () => {
		expect(lookFromAvatar({ shape: 'spark', color: '#22c55e' })).toEqual({ shape: 'spark', color: 4 });
		expect(lookFromAvatar({ shape: 'orb', color: '#2f7bff' })).toEqual({ shape: 'orb', color: 6 });
	});

	it('defaults a missing or unknown shape to orb', () => {
		expect(lookFromAvatar(null)).toEqual({ shape: 'orb', color: 6 });
		expect(lookFromAvatar({ shape: 'cube' as never, color: '#ec4899' })).toEqual({ shape: 'orb', color: 8 });
	});
});

describe('palette helpers', () => {
	it('has 8 shapes and 10 named colours', () => {
		expect(SHAPES).toHaveLength(8);
		expect(COLORS.map((c) => c.name)).toEqual([
			'ember', 'coral', 'amber', 'moss', 'teal', 'sky', 'iris', 'rose', 'sand', 'stone'
		]);
	});

	it('builds token vars', () => {
		expect(colorVar(3)).toBe('var(--av-3)');
		expect(colorVar(10, true)).toBe('var(--av-10-soft)');
	});

	it('colorFromId is stable and in range', () => {
		expect(colorFromId('abc')).toBe(colorFromId('abc'));
		for (const id of ['', 'a', 'agent-1', 'x'.repeat(50)]) {
			const n = colorFromId(id);
			expect(n).toBeGreaterThanOrEqual(1);
			expect(n).toBeLessThanOrEqual(10);
		}
	});
});
