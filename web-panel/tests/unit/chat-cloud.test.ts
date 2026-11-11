import { describe, it, expect, vi, beforeEach } from 'vitest';
import { startThread, sendInThread } from '$lib/state/chat';
import { api } from '$lib/api';
import type { SendPayload } from '$lib/api/types';

type Call = { method: string; path: string; body: unknown; form?: FormData; contentType?: string };
let calls: Call[] = [];

function hub(opts: { uploadFails?: boolean } = {}) {
	calls = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (path: string, init: RequestInit = {}) => {
			const method = (init.method ?? 'GET').toUpperCase();
			const form = init.body instanceof FormData ? init.body : undefined;
			const body = typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
			const headers = (init.headers ?? {}) as Record<string, string>;
			calls.push({ method, path, body, ...(form ? { form } : {}), ...(headers['Content-Type'] ? { contentType: headers['Content-Type'] } : {}) });
			const reply = (status: number, data?: unknown) => new Response(data === undefined ? null : JSON.stringify(data), { status });
			if (method === 'POST' && path === '/api/threads')
				return reply(201, { thread: { id: 't1', title: body.title, node_id: body.node_id ?? null, created_at: 1, updated_at: 1 } });
			if (method === 'POST' && path === '/api/files') {
				if (opts.uploadFails) return reply(413, { error: { code: 'file_too_large', message: 'Files can be up to 20 MB.' } });
				const f = form!.get('file') as File;
				return reply(201, { file: { id: `f_${f.name}`, name: f.name, mime: f.type, size: f.size, created_at: 1, thread_id: form!.get('thread_id') } });
			}
			if (method === 'POST' && path.endsWith('/messages'))
				return reply(202, {
					message: { id: 'm1', thread_id: 't1', role: 'user', content: body.content, task_id: 'k1', created_at: 1 },
					task: { id: 'k1', thread_id: 't1', node_id: 'cloud', title: 'x', status: 'queued', mode: 'fast', model: '', started_at: 1, steps_done: 0 }
				});
			if (method === 'POST' && path === '/api/secrets') return reply(201, { secret: { id: 'abc' } });
			if (method === 'GET' && path === '/api/projects') return reply(200, { projects: [] });
			return reply(204);
		})
	);
}

const payload = (over: Partial<SendPayload> = {}): SendPayload => ({
	content: 'make me a report',
	nodeId: 'cloud',
	secretId: 'h1',
	model: 'gpt-4.1',
	mode: 'fast',
	...over
});

beforeEach(() => hub());

describe('cloud chats', () => {
	it('"cloud" is a per-message choice: the thread is not pinned to it', async () => {
		expect(await startThread(payload())).toBe('t1');
		expect(calls.find((c) => c.path === '/api/threads')!.body).toEqual({ title: 'make me a report' });
		expect(calls.find((c) => c.path.endsWith('/messages'))!.body).toMatchObject({
			node_id: 'cloud',
			model_secret_id: 'h1',
			model: 'gpt-4.1'
		});
	});
});

describe('attachments', () => {
	const file = (name: string) => new File(['hello'], name, { type: 'text/plain' });

	it('uploads into the chat first, then tells the agent the file ids', async () => {
		expect(await sendInThread('t9', payload({ files: [file('a.txt'), file('b.csv')] }))).toBe(true);
		const uploads = calls.filter((c) => c.path === '/api/files');
		expect(uploads).toHaveLength(2);
		expect(uploads[0]!.form!.get('thread_id')).toBe('t9');
		const sent = calls.find((c) => c.path.endsWith('/messages'))!.body as { content: string };
		expect(sent.content).toContain('make me a report');
		expect(sent.content).toContain('[Attached file: a.txt (file_id: f_a.txt)]');
		expect(sent.content).toContain('[Attached file: b.csv (file_id: f_b.csv)]');
		// uploads happen before the message
		expect(calls.findIndex((c) => c.path === '/api/files')).toBeLessThan(calls.findIndex((c) => c.path.endsWith('/messages')));
		// the browser sets the multipart boundary itself
		expect(uploads[0]!.contentType).toBeUndefined();
	});

	it('an attachment-only message is allowed', async () => {
		expect(await startThread(payload({ content: '', files: [file('only.txt')] }))).toBe('t1');
		const sent = calls.find((c) => c.path.endsWith('/messages'))!.body as { content: string };
		expect(sent.content).toBe('[Attached file: only.txt (file_id: f_only.txt)]');
		expect(calls.find((c) => c.path === '/api/threads')!.body).toEqual({ title: 'only.txt' });
	});

	it('a failed upload keeps the text (returns false) and sends nothing', async () => {
		hub({ uploadFails: true });
		expect(await sendInThread('t9', payload({ files: [file('big.bin')] }))).toBe(false);
		expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(false);
	});

	it('a failed upload for a new chat cleans up the thread', async () => {
		hub({ uploadFails: true });
		expect(await startThread(payload({ files: [file('big.bin')] }))).toBeNull();
		expect(calls.some((c) => c.method === 'DELETE' && c.path === '/api/threads/t1')).toBe(true);
	});
});

describe('api helpers', () => {
	it('createSecret for a Synus key sends the plain value and no sealed blobs', async () => {
		await api.createSecret({ id: 'abc', kind: 'model', label: 'Mine', meta: { provider: 'openai', storage: 'hub', api_style: 'openai_chat', default_model: 'gpt-4.1' }, value: 'sk-test' });
		const c = calls.find((x) => x.path === '/api/secrets')!;
		expect(c.body).toMatchObject({ value: 'sk-test', meta: { storage: 'hub' } });
		expect(c.body).not.toHaveProperty('sealed');
	});
});
