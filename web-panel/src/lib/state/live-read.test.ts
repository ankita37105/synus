import { describe, expect, it, beforeEach } from 'vitest';
import { live } from '$lib/state/live.svelte';
import type { StoredEvent } from '$lib/sync/types';

let seq = 0;
const E = (kind: StoredEvent['kind'], payload: unknown): StoredEvent => ({ seqId: ++seq, threadId: 't1', kind, payload, createdAt: 1000 + seq });
const msg = (id: string, extra: object = {}) => ({ id, thread_id: 't1', role: 'user', content: id, task_id: 'k1', created_at: 5000 + seq, ...extra });

describe('message_read live event', () => {
	beforeEach(() => {
		live.messages['t1'] = [];
		live.apply(E('message', msg('m1')));
		live.apply(E('message', msg('m2')));
	});

	it('sets read_at on the listed messages only', () => {
		live.apply(E('message_read', { thread_id: 't1', task_id: 'k1', message_ids: ['m2'], read_at: '2026-11-23T10:00:00Z' }));
		const l = live.messages['t1']!;
		expect(l.find((m) => m.id === 'm1')?.read_at).toBeUndefined();
		expect(l.find((m) => m.id === 'm2')?.read_at).toBe('2026-11-23T10:00:00Z');
	});

	it('falls back to the event thread when the payload has none', () => {
		live.apply(E('message_read', { message_ids: ['m1'], read_at: '2026-11-23T10:01:00Z' }));
		expect(live.messages['t1']!.find((m) => m.id === 'm1')?.read_at).toBe('2026-11-23T10:01:00Z');
	});

	it('a re-emitted message carrying read_at updates it, and a later one without keeps it', () => {
		live.apply(E('message', msg('m1', { read_at: '2026-11-23T10:02:00Z' })));
		expect(live.messages['t1']!.find((m) => m.id === 'm1')?.read_at).toBe('2026-11-23T10:02:00Z');
		live.apply(E('message', msg('m1')));
		expect(live.messages['t1']!.find((m) => m.id === 'm1')?.read_at).toBe('2026-11-23T10:02:00Z');
	});
});
