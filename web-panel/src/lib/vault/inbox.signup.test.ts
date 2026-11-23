import { describe, it, expect, vi } from 'vitest';

vi.mock('$lib/api/pvault', () => ({ pvault: {} }));
vi.mock('./session', () => ({ getRing: () => ({}) }));
vi.mock('./items', () => ({
	uniqueLabel: (_all: unknown, l: string) => l,
	saveItem: async (o: { existing?: { id: string; version: number } | null; type: string; payload: Record<string, unknown> }) => ({
		item: { id: o.existing?.id ?? 'new', type: o.type, version: (o.existing?.version ?? 0) + 1, payload: o.payload, label: String(o.payload.label) }
	})
}));

import { applyMessage } from './inbox';
import type { VaultItem } from './items';
import type { InboxMessage } from './crypto';

const msg = (extra: Record<string, unknown> = {}): InboxMessage => ({
	type: 'save_login',
	node_id: 'n1',
	ts: 1700000000,
	payload: { origin: 'https://example.com', username: 'a@b.c', password: 'pw-new', label: 'example.com', ...extra }
});
const existing = (payload: Record<string, unknown>): VaultItem =>
	({ id: 'e1', type: 'login', version: 2, label: 'example.com', payload: { v: 1, label: 'example.com', origins: ['https://example.com'], username: 'a@b.c', password: 'pw-old', scope: 'all', notes: 'old', ...payload } }) as unknown as VaultItem;

describe('applyMessage save_login with signup_id', () => {
	it('new item carries signup_id, notes and created_at', async () => {
		const r = await applyMessage(msg({ signup_id: 's1', notes: '  made by agent  ' }), []);
		const p = r.item.payload as Record<string, unknown>;
		expect(r.kind).toBe('logins');
		expect(p.signup_id).toBe('s1');
		expect(p.notes).toBe('made by agent');
		expect(p.created_at).toBe(1700000000);
		expect(p.source).toBe('agent');
		expect(p.source_node).toBe('n1');
	});
	it('falls back to default notes and caps length', async () => {
		expect(String((await applyMessage(msg(), [])).item.payload.notes)).toContain('Saved by your server on');
		expect(String((await applyMessage(msg({ notes: 'x'.repeat(900) }), [])).item.payload.notes)).toHaveLength(500);
	});
	it('same signup_id replaces the password without review', async () => {
		const ex = existing({ source: 'agent', source_node: 'n1', signup_id: 's1', signup_rev: 1, label: 'keep me' });
		const r = await applyMessage(msg({ signup_id: 's1', signup_rev: 2, notes: 'new note' }), [ex]);
		const p = r.item.payload as Record<string, unknown>;
		expect(r.kind).toBe('logins');
		expect(r.item.id).toBe('e1');
		expect(p.password).toBe('pw-new');
		expect(p.label).toBe('keep me');
		expect(p.notes).toBe('new note');
		expect((p.previous_passwords as { password: string }[])[0].password).toBe('pw-old');
		expect(p.pending_review).toBeUndefined();
	});
	it('an older revision of the same signup never overwrites a newer one', async () => {
		const ex = existing({ source: 'agent', source_node: 'n1', signup_id: 's1', signup_rev: 2 });
		const r = await applyMessage(msg({ signup_id: 's1', signup_rev: 1 }), [ex]);
		expect(r.kind).toBe('same');
		expect((r.item.payload as Record<string, unknown>).password).toBe('pw-old');
	});
	it('same signup_id from another server goes to review', async () => {
		const r = await applyMessage(msg({ signup_id: 's1' }), [existing({ source: 'agent', source_node: 'n2', signup_id: 's1' })]);
		expect(r.kind).toBe('review');
	});
	it('different signup_id goes to review', async () => {
		const r = await applyMessage(msg({ signup_id: 's2' }), [existing({ source: 'agent', signup_id: 's1' })]);
		expect(r.kind).toBe('review');
	});
	it('non-agent existing goes to review even with a signup_id', async () => {
		const r = await applyMessage(msg({ signup_id: 's1' }), [existing({ signup_id: 's1' })]);
		expect(r.kind).toBe('review');
	});
});
