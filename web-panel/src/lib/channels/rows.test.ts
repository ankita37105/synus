import { describe, expect, it } from 'vitest';
import { channelHref, channelRow, channelRows } from './rows';
import type { Channel } from '$lib/api/channels';

const ch = (over: Partial<Channel> = {}): Channel => ({
	id: 'c1',
	name: 'Launch',
	lead_bot_id: 'b2',
	last_preview: 'hub preview',
	updated_at: 1_700_000_000,
	created_at: 1_700_000_000,
	members: [
		{ bot_id: 'b1', handle: 'eng', name: 'Engineer', avatar: { shape: 'square', color: 2 }, lead: false },
		{ bot_id: 'b2', handle: 'ops', name: 'Ops', avatar: { shape: 'bogus', color: 99 }, lead: true }
	],
	...over
});

describe('channelRow', () => {
	it('puts the lead first, maps looks and keeps handles', () => {
		const r = channelRow(ch());
		expect(r.members.map((m) => m.id)).toEqual(['b2', 'b1']);
		expect(r.members[0]!.look).toEqual({ shape: 'orb', color: 6 }); // invalid avatar falls back
		expect(r.members[1]!.look).toEqual({ shape: 'square', color: 2 });
		expect((r.members[1] as { handle?: string }).handle).toBe('eng');
		expect(r.preview).toBe('hub preview');
		expect(r.lastAt).toBe(new Date(1_700_000_000_000).toISOString());
		expect(r.unread).toBeUndefined();
	});
	it('takes unread, running bots and a fresher preview from the options', () => {
		const r = channelRow(ch(), { unread: () => 3, running: () => ['b1'], preview: () => 'live text' });
		expect(r.unread).toBe(3);
		expect(r.preview).toBe('live text');
		expect(r.members.find((m) => m.id === 'b1')!.status).toBe('running');
		expect(r.members.find((m) => m.id === 'b2')!.status).toBe('idle');
	});
});

describe('channelRows', () => {
	it('sorts most recent first and builds hrefs', () => {
		const rows = channelRows([ch({ id: 'old', updated_at: 10 }), ch({ id: 'new', updated_at: 20 })]);
		expect(rows.map((r) => r.id)).toEqual(['new', 'old']);
		expect(channelHref('a b')).toBe('/chat/channel/a%20b');
	});
});
