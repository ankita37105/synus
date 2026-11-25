// "Answers as" mock: default bot unless chosen, choose / clear, archived or foreign bots refused,
// the push state the server reports, and the Slack token envelopes the panel seals.
import { beforeAll, describe, expect, it } from 'vitest';
import { routes } from './router';
import { S } from './state';
import { registerGatewayBotsMock, gatewayBotHooks } from './gatewayBots';
import { defaultBot } from './bots';
import { platformTokenEnvelope, PLATFORM_ENV } from '../index';

const UID = 'usr_gw01';
const NODE = 'node_gw01';

beforeAll(() => {
	registerGatewayBotsMock();
	S.nodes.push({ id: NODE, user_id: UID, name: 'vps' } as never);
});

async function call(method: string, path: string, body: Record<string, unknown> = {}) {
	const r = routes.find((x) => x.method === method && x.re.test(path));
	if (!r) throw new Error(`no route ${method} ${path}`);
	const res = await r.h({ uid: UID, sid: 's', body, m: path.match(r.re)!, q: new URLSearchParams() });
	return { status: res.status, data: await res.json() };
}
const PATH = `/api/nodes/${NODE}/gateway-bots`;

describe('gateway bots mock', () => {
	it('answers as the default bot until one is chosen, then back', async () => {
		const def = defaultBot(UID);
		const ada = { ...def, id: 'bot_ada', name: 'Ada', is_default: false, handle: 'ada', archived_at: null as number | null };
		S.bots.push(ada as never);

		let r = await call('GET', PATH);
		expect(r.status).toBe(200);
		expect(r.data.supported).toBe(true);
		expect(r.data.platforms.map((p: { platform: string }) => p.platform)).toEqual(['telegram', 'discord', 'slack']);
		for (const p of r.data.platforms) expect(p).toMatchObject({ bot_id: def.id, chosen: false });

		r = await call('PUT', PATH, { platform: 'slack', bot_id: 'bot_ada' });
		expect(r.status).toBe(200);
		expect(r.data.push.state).toBe('pushed');
		expect(r.data.platforms.find((p: { platform: string }) => p.platform === 'slack')).toMatchObject({ bot_id: 'bot_ada', bot_name: 'Ada', chosen: true });
		expect(r.data.platforms.find((p: { platform: string }) => p.platform === 'telegram').chosen).toBe(false);
		expect(gatewayBotHooks.lastPut).toEqual({ platform: 'slack', bot_id: 'bot_ada' });

		r = await call('PUT', PATH, { platform: 'slack', bot_id: '' });
		expect(r.data.platforms.find((p: { platform: string }) => p.platform === 'slack')).toMatchObject({ bot_id: def.id, chosen: false });

		// an archived bot answers as the default again, and cannot be chosen
		await call('PUT', PATH, { platform: 'discord', bot_id: 'bot_ada' });
		ada.archived_at = 1;
		expect((await call('GET', PATH)).data.platforms.find((p: { platform: string }) => p.platform === 'discord').chosen).toBe(false);
		expect((await call('PUT', PATH, { platform: 'discord', bot_id: 'bot_ada' })).status).toBe(404);
	});

	it('refuses unknown platforms, unknown bots and other users servers', async () => {
		expect((await call('PUT', PATH, { platform: 'irc', bot_id: '' })).status).toBe(400);
		expect((await call('PUT', PATH, { platform: 'telegram', bot_id: 'nope' })).status).toBe(404);
		expect((await call('GET', '/api/nodes/node_other/gateway-bots')).status).toBe(404);
	});

	it('reports an old link and an offline server', async () => {
		gatewayBotHooks.push = 'offline';
		expect((await call('PUT', PATH, { platform: 'telegram', bot_id: '' })).data.push.state).toBe('offline');
		gatewayBotHooks.push = 'pushed';
		gatewayBotHooks.supported = false;
		const r = await call('PUT', PATH, { platform: 'telegram', bot_id: '' });
		expect(r.data.supported).toBe(false);
		expect(r.data.push.state).toBe('old_link');
		gatewayBotHooks.supported = true;
	});
});

describe('platform token envelopes', () => {
	it('carries the right env name and label for both Slack tokens', () => {
		const bot = platformTokenEnvelope('s1', 'slack', 'xoxb-1');
		const app = platformTokenEnvelope('s2', 'slack_app', 'xapp-1');
		expect(bot).toMatchObject({ kind: 'platform_token', platform: 'slack', env: 'SLACK_BOT_TOKEN', label: 'Slack bot token', value: 'xoxb-1' });
		expect(app).toMatchObject({ platform: 'slack_app', env: 'SLACK_APP_TOKEN', label: 'Slack app token' });
		expect(PLATFORM_ENV.telegram).toBe('TELEGRAM_BOT_TOKEN');
		expect(platformTokenEnvelope('s3', 'discord', 'd').label).toBe('Discord bot token');
	});
});
