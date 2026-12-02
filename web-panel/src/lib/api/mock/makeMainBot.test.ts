// "Make main bot" mock: the flag moves, chats without a bot_id stay with the old main bot,
// archived and foreign bots are refused.
import { beforeAll, describe, expect, it } from 'vitest';
import { routes } from './router';
import { S } from './state';
import { registerBotRoutes, defaultBot, threadBotId } from './bots';

const UID = 'usr_mm01';

beforeAll(() => registerBotRoutes());

async function call(method: string, path: string, uid = UID, body: Record<string, unknown> = {}) {
	const r = routes.find((x) => x.method === method && x.re.test(path));
	if (!r) throw new Error(`no route ${method} ${path}`);
	const res = await r.h({ uid, sid: 's', body, m: path.match(r.re)!, q: new URLSearchParams() });
	return { status: res.status, data: res.status === 204 ? null : await res.json() };
}

describe('make main bot mock', () => {
	it('moves the flag, keeps legacy chats with the old main bot, refuses archived and foreign bots', async () => {
		const old = defaultBot(UID);
		const mk = (id: string, uid = UID, extra = {}) =>
			({ ...old, id, user_id: uid, name: id, handle: id, is_default: false, archived_at: null, ...extra }) as never;
		S.bots.push(mk('bot_mm_new'), mk('bot_mm_arch', UID, { archived_at: 5 }), mk('bot_mm_foreign', 'usr_other'));
		S.threads.push({ id: 'thr_mm1', user_id: UID, title: 'legacy', bot_id: '' } as never);
		const legacy = S.threads.find((t) => t.id === 'thr_mm1')!;
		expect(threadBotId(UID, legacy)).toBe(old.id);

		expect((await call('PUT', '/api/bots/bot_mm_foreign/default')).status).toBe(404);
		const arch = await call('PUT', '/api/bots/bot_mm_arch/default');
		expect(arch.status).toBe(409);
		expect(arch.data.error?.code ?? arch.data.code).toBe('bot_archived');

		const ok = await call('PUT', '/api/bots/bot_mm_new/default');
		expect(ok.status).toBe(200);
		expect(ok.data.bot.is_default).toBe(true);
		expect(S.bots.filter((b) => b.user_id === UID && b.is_default).map((b) => b.id)).toEqual(['bot_mm_new']);
		expect(defaultBot(UID).id).toBe('bot_mm_new');
		expect(threadBotId(UID, legacy)).toBe(old.id);
	});
});
