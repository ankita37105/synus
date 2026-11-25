import { describe, expect, it } from 'vitest';
import { systemMetaOf } from './systemMeta';
import { routineMeta } from './routines';

describe('systemMetaOf', () => {
	it('reads a routine line by line or by legacy type', () => {
		const a = systemMetaOf({ role: 'system', meta: '{"line":"routine_ran","type":"routine_ran","routine_id":"r"}' });
		expect(a?.kind).toBe('routine');
		const b = systemMetaOf({ role: 'system', meta: { type: 'routine_created', routine_id: 'r' } });
		expect(b?.kind).toBe('routine');
		expect(routineMeta({ line: 'routine_created', routine_id: 'r' })?.type).toBe('routine_created');
	});
	it('reads a bot line', () => {
		expect(systemMetaOf({ role: 'system', meta: '{"line":"guard","bots":["a"]}' })?.kind).toBe('bot');
	});
	it('is exactly one kind, or null', () => {
		expect(systemMetaOf({ role: 'system', meta: '{"line":"routine_ran"}' })).toBeNull();
		expect(systemMetaOf({ role: 'system', meta: '' })).toBeNull();
		expect(systemMetaOf({ role: 'assistant', meta: '{"line":"guard"}' })).toBeNull();
	});
});
