// Phase 4 API adapters (api/botControls.ts): hub shapes -> panel shapes, request shapes, error text.
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { adaptBotConnector, adaptReview, adaptRules, validateRules, SOURCE_TEXT, api } from '$lib/api';
import { setUnauthorizedHandler } from '$lib/api/client';

function respond(status: number, body?: unknown) {
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => new Response(status === 204 ? null : JSON.stringify(body ?? {}), { status }))
	);
}
const lastCall = () => (fetch as ReturnType<typeof vi.fn>).mock.calls.at(-1)! as [string, RequestInit & { headers: Record<string, string> }];

beforeEach(() => setUnauthorizedHandler(() => {}));

describe('adapters', () => {
	it('adaptRules fills defaults and drops junk', () => {
		expect(adaptRules(null)).toEqual({ rules: '', allow: [], block: [], reviewer: 'off' });
		expect(adaptRules({ rules: 'Ask first', allow: ['a', 3, 'b'], block: 'x', reviewer: 'strict' })).toEqual({
			rules: 'Ask first',
			allow: ['a', 'b'],
			block: [],
			reviewer: 'strict'
		});
		expect(adaptRules({ reviewer: 'paranoid' }).reviewer).toBe('off');
	});
	it('adaptBotConnector keeps the access and falls back to off', () => {
		expect(adaptBotConnector({ connector_id: 'c1', name: 'Gmail', type: 'google', access: 'write' })).toEqual({
			connector_id: 'c1',
			name: 'Gmail',
			type: 'google',
			access: 'write'
		});
		expect(adaptBotConnector({ connector_id: 'c2', name: 'X', type: 't', access: 'root' }).access).toBe('off');
	});
	it('adaptReview maps a Bypass block and tolerates missing fields', () => {
		const r = adaptReview({ id: 'r1', tool: 'bash', summary: 's', verdict: 'deny', source: 'block_list', reason: 'why', bypass: true, where: 'node', created_at: 5 });
		expect(r).toMatchObject({ id: 'r1', verdict: 'deny', source: 'block_list', bypass: true, where: 'node', created_at: 5 });
		const bare = adaptReview({ id: 'r2' });
		expect(bare).toMatchObject({ verdict: 'escalate', source: 'reviewer', bypass: false, where: 'hub', created_at: 0 });
	});
	it('every source has plain words', () => {
		for (const s of ['block_list', 'allow_list', 'connector_access', 'reviewer', 'cache', 'user'] as const) expect(SOURCE_TEXT[s]).toBeTruthy();
	});
});

describe('validateRules', () => {
	const ok = { rules: 'x', allow: [], block: [], reviewer: 'off' as const };
	it('accepts the limits and rejects past them', () => {
		expect(validateRules(ok)).toBeNull();
		expect(validateRules({ ...ok, rules: 'a'.repeat(4000) })).toBeNull();
		expect(validateRules({ ...ok, rules: 'a'.repeat(4001) })).toMatch(/4,000/);
		expect(validateRules({ ...ok, allow: Array(51).fill('a') })).toMatch(/50/);
		expect(validateRules({ ...ok, block: ['a'.repeat(201)] })).toMatch(/200/);
	});
});

describe('requests', () => {
	it('PUTs the rules body and adapts the answer', async () => {
		respond(200, { rules: 'r', allow: ['a'], block: [], reviewer: 'review' });
		const out = await api.saveBotRules('bot 1', { rules: 'r', allow: ['a'], block: [], reviewer: 'review' });
		const [url, init] = lastCall();
		expect(url).toBe('/api/bots/bot%201/rules');
		expect(init.method).toBe('PUT');
		expect(JSON.parse(String(init.body))).toEqual({ rules: 'r', allow: ['a'], block: [], reviewer: 'review' });
		expect(out.reviewer).toBe('review');
	});
	it('surfaces a plain {error: string} from the hub', async () => {
		respond(400, { error: 'rules are too long' });
		await expect(api.saveBotRules('b', { rules: 'x', allow: [], block: [], reviewer: 'off' })).rejects.toThrow('rules are too long');
	});
	it('lists connectors from an array and sets access', async () => {
		respond(200, [{ connector_id: 'c', name: 'Gmail', type: 'google', access: 'read' }]);
		expect((await api.botConnectors('b'))[0]!.access).toBe('read');
		respond(204);
		await api.setBotConnectorAccess('b', 'c/1', 'write');
		const [url, init] = lastCall();
		expect(url).toBe('/api/bots/b/connectors/c%2F1');
		expect(JSON.parse(String(init.body))).toEqual({ access: 'write' });
	});
	it('reviews: sends the before cursor and limit', async () => {
		respond(200, [{ id: 'r1', created_at: 10 }]);
		const rows = await api.botReviews('b', { before: 99, limit: 20 });
		expect(lastCall()[0]).toBe('/api/bots/b/reviews?before=99&limit=20');
		expect(rows).toHaveLength(1);
		await api.botReviews('b');
		expect(lastCall()[0]).toBe('/api/bots/b/reviews');
	});
	it('memory: passes bot and scope', async () => {
		respond(200, { memories: [] });
		await api.memory('', { bot: 'b1', scope: 'bot' });
		expect(lastCall()[0]).toBe('/api/memory?bot=b1&scope=bot');
	});
	it('transcribe: multipart field audio, returns the text; the hub message comes through on 400', async () => {
		respond(200, { text: 'hello there' });
		expect(await api.transcribe(new Blob(['x'], { type: 'audio/webm' }))).toBe('hello there');
		const form = lastCall()[1].body as FormData;
		expect(form.get('audio')).toBeInstanceOf(Blob);
		respond(400, { error: 'Add an OpenAI or Groq key in Settings to transcribe audio' });
		await expect(api.transcribe(new Blob(['x']))).rejects.toThrow(/Add an OpenAI or Groq key/);
	});
});
