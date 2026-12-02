// The mock message search: per-user, case-insensitive, all words, snippet offsets.
import { beforeAll, describe, expect, it } from 'vitest';
import { routes } from './router';
import { registerSearchRoutes } from './search';
import { S } from './state';

beforeAll(() => registerSearchRoutes());

async function search(uid: string, q: string) {
	const r = routes.find((x) => x.method === 'GET' && x.re.test('/api/search/messages'))!;
	const res = await r.h({ uid, sid: 's', body: {}, m: '/api/search/messages'.match(r.re)!, q: new URLSearchParams({ q }) });
	return (await res.json()).results as { message_id: string; snippet: string; matches: [number, number][] }[];
}

describe('mock message search', () => {
	it('finds only the signed-in user\'s messages and marks the match', async () => {
		const th = (id: string, user_id: string) => ({ id, user_id, title: id, node_id: '', project_id: null, created_at: 1, updated_at: 1, bot_id: 'b', kind: 'topic' }) as never;
		S.threads.push(th('thr_s1', 'u_s1'), th('thr_s2', 'u_s2'));
		const msg = (id: string, thread_id: string, user_id: string, content: string) =>
			({ id, user_id, thread_id, role: 'user', content, created_at: 5 }) as never;
		S.messages.push(msg('ms1', 'thr_s1', 'u_s1', 'Please Deploy staging'), msg('ms2', 'thr_s2', 'u_s2', 'deploy secret'));
		const mine = await search('u_s1', 'DEPLOY');
		expect(mine.map((x) => x.message_id)).toEqual(['ms1']);
		const [a, b] = mine[0].matches[0];
		expect(mine[0].snippet.slice(a, b)).toBe('Deploy');
		expect(await search('u_s1', 'deploy nope')).toEqual([]);
		expect((await search('u_s2', 'deploy')).map((x) => x.message_id)).toEqual(['ms2']);
	});
});
