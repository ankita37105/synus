// The channels mock on its own: CRUD, cap 6 (409 channel_full), lead hand-over, mention routing.
import { beforeAll, describe, expect, it } from 'vitest';
import { routes } from './router';
import { registerChannelRoutes, mentionedMembers } from './channels';
import { registerBotRosterRoutes, botsOf } from './botRoster';

beforeAll(() => {
	registerBotRosterRoutes();
	registerChannelRoutes();
});

const UID = 'usr_test01';
async function call(method: string, path: string, body: Record<string, unknown> = {}) {
	const r = routes.find((x) => x.method === method && x.re.test(path));
	if (!r) throw new Error(`no route ${method} ${path}`);
	const res = await r.h({ uid: UID, sid: 's', body, m: path.match(r.re)!, q: new URLSearchParams() });
	return { status: res.status, data: res.status === 204 ? null : await res.json() };
}

describe('channels mock', () => {
	it('creates, caps at 6, hands the lead over and routes mentions', async () => {
		const bots = botsOf(UID);
		expect(bots).toHaveLength(7);
		const ids = bots.map((b) => b.id);

		const tooMany = await call('POST', '/api/channels', { name: 'x', bot_ids: ids });
		expect(tooMany.status).toBe(409);
		expect(tooMany.data.error.code).toBe('channel_full');

		const made = await call('POST', '/api/channels', { name: 'Ops room', bot_ids: ids.slice(1, 6), lead_bot_id: ids[2] });
		expect(made.status).toBe(201);
		const c = made.data.channel;
		expect(c.lead_bot_id).toBe(ids[2]);
		expect(c.members).toHaveLength(5);

		expect((await call('POST', `/api/channels/${c.id}/members`, { bot_id: ids[6] })).data.channel.members).toHaveLength(6);
		const full = await call('POST', `/api/channels/${c.id}/members`, { bot_id: ids[0] });
		expect(full.status).toBe(409);
		expect(full.data.error.code).toBe('channel_full');

		const after = await call('DELETE', `/api/channels/${c.id}/members/${ids[2]}`);
		expect(after.data.channel.members).toHaveLength(5);
		expect(after.data.channel.lead_bot_id).toBe(ids[1]); // next member leads

		expect((await call('PUT', `/api/channels/${c.id}/lead`, { bot_id: ids[4] })).data.channel.lead_bot_id).toBe(ids[4]);
		expect((await call('PUT', `/api/channels/${c.id}/lead`, { bot_id: ids[0] })).status).toBe(400);

		const handles = bots.map((b) => b.handle);
		expect(mentionedMembers(UID, c.id, `hi @${handles[3]} and @${handles[0]}, @${handles[3]}`).map((b) => b.id)).toEqual([ids[3]]);
		const all = mentionedMembers(UID, c.id, '@everyone status please').map((b) => b.id);
		expect(all[0]).toBe(ids[4]); // lead first
		expect(all).toHaveLength(5);

		const list = await call('GET', '/api/channels');
		expect(list.data.channels.map((x: { id: string }) => x.id)).toContain(c.id);
	});
});
