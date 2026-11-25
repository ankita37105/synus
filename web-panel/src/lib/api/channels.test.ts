import { describe, expect, it } from 'vitest';
import { lookOf, parseMeta, systemLineOf } from './channels';

describe('parseMeta', () => {
	it('reads a JSON string or an object', () => {
		expect(parseMeta('{"line":"messaged","bots":["b1"],"link_id":"l1","text":"hi"}')).toEqual({ line: 'messaged', bots: ['b1'], link_id: 'l1', text: 'hi' });
		expect(parseMeta({ line: 'exchange', bots: ['a', 'b'], link_id: 'l1', count: 4 })).toEqual({ line: 'exchange', bots: ['a', 'b'], link_id: 'l1', count: 4 });
		expect(parseMeta({ line: 'guard', bots: ['a', 'b'], code: 'pair_rate', text: 'Stopped' })?.code).toBe('pair_rate');
	});
	it('ignores empty, malformed and unknown meta', () => {
		expect(parseMeta('')).toBeNull();
		expect(parseMeta(undefined)).toBeNull();
		expect(parseMeta(null)).toBeNull();
		expect(parseMeta('{oops')).toBeNull();
		expect(parseMeta('[1]')).toBeNull();
		expect(parseMeta({ line: 'party' })).toBeNull();
		expect(parseMeta({ line: 'joined', bots: ['b1', 3, null] })).toEqual({ line: 'joined', bots: ['b1'] });
	});
	it('only system messages are system lines', () => {
		const meta = '{"line":"left","bots":["b1"]}';
		expect(systemLineOf({ role: 'system', meta })?.line).toBe('left');
		expect(systemLineOf({ role: 'assistant', meta })).toBeNull();
	});
});

describe('lookOf', () => {
	it('falls back to orb / 6 for unknown avatars', () => {
		expect(lookOf(null)).toEqual({ shape: 'orb', color: 6 });
		expect(lookOf({ shape: 'hex', color: 3 })).toEqual({ shape: 'hex', color: 3 });
	});
});
