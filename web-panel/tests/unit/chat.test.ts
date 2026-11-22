import { describe, it, expect, vi, beforeEach } from 'vitest';
import { startThread, sendInThread } from '$lib/state/chat';
import { notices } from '$lib/state/notices.svelte';
import { toast } from '$lib/state/toast.svelte';
import type { SendPayload } from '$lib/api/types';

type Call = { method: string; path: string; body: unknown };
let calls: Call[] = [];

/** A tiny fake hub. `messageStatus` decides how POST /messages answers. */
function hub(messageStatus: 200 | 409) {
	calls = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (path: string, init: RequestInit = {}) => {
			const method = (init.method ?? 'GET').toUpperCase();
			const body = init.body ? JSON.parse(init.body as string) : undefined;
			calls.push({ method, path, body });
			const reply = (status: number, data?: unknown) =>
				new Response(data === undefined ? null : JSON.stringify(data), { status });
			if (method === 'POST' && path === '/api/threads')
				return reply(201, { thread: { id: 't1', title: body.title, project_id: body.project_id ?? null, created_at: 1, updated_at: 1 } });
			if (method === 'POST' && path.endsWith('/messages')) {
				if (messageStatus === 409)
					return reply(409, { error: { code: 'no_server_available', message: 'Connect a server in Settings → Servers' } });
				return reply(202, {
					message: { id: 'm1', thread_id: 't1', role: 'user', content: body.content, task_id: 'k1', created_at: 1 },
					task: { id: 'k1', thread_id: 't1', node_id: 'n1', title: 'x', status: 'queued', mode: 'fast', model: '', started_at: 1, steps_done: 0 }
				});
			}
			if (method === 'GET' && path === '/api/projects') return reply(200, { projects: [] });
			return reply(204);
		})
	);
}

const payload = (over: Partial<SendPayload> = {}): SendPayload => ({
	content: 'hello',
	nodeId: 'auto',
	secretId: '',
	model: '',
	mode: 'fast',
	...over
});

beforeEach(() => {
	notices.noServer = false;
});

describe('sending with server "auto"', () => {
	it('does not pin a server on the new thread and sends node_id "auto"', async () => {
		hub(200);
		expect(await startThread(payload({ projectId: 'p9' }))).toBe('t1');
		const thread = calls.find((c) => c.path === '/api/threads')!;
		expect(thread.body).toEqual({ title: 'hello', project_id: 'p9' }); // no node_id
		const msg = calls.find((c) => c.path.endsWith('/messages'))!;
		expect(msg.body).toMatchObject({ content: 'hello', node_id: 'auto', mode: 'fast' });
		expect(msg.body).not.toHaveProperty('model_secret_id'); // empty -> omitted
	});

	it('passes an explicit server and model key through', async () => {
		hub(200);
		await sendInThread('t1', payload({ nodeId: 'n7', secretId: 's1', model: 'gpt-4.1' }));
		expect(calls.find((c) => c.path.endsWith('/messages'))!.body).toMatchObject({ node_id: 'n7', model_secret_id: 's1', model: 'gpt-4.1' });
	});
});

describe('Bypass on a new chat', () => {
	it('rides on the first message (no separate settings call before the run)', async () => {
		hub(200);
		expect(await startThread(payload({ bypass: true }))).toBe('t1');
		expect(calls.find((c) => c.path.endsWith('/messages'))!.body).toMatchObject({ bypass: true });
		expect(calls.some((c) => c.path.endsWith('/settings'))).toBe(false);
	});

	it('sends bypass false when off, and nothing when not given', async () => {
		hub(200);
		await startThread(payload({ bypass: false }));
		expect(calls.find((c) => c.path.endsWith('/messages'))!.body).toMatchObject({ bypass: false });
		hub(200);
		await sendInThread('t1', payload());
		expect(calls.find((c) => c.path.endsWith('/messages'))!.body).not.toHaveProperty('bypass');
	});
});

describe('409 no_server_available', () => {
	it('shows the inline notice (no toast) when replying in a thread', async () => {
		hub(409);
		const err = vi.spyOn(toast, 'err');
		expect(await sendInThread('t1', payload())).toBe(false);
		expect(notices.noServer).toBe(true);
		expect(err).not.toHaveBeenCalled();
	});

	it('shows the notice and cleans up the half-created thread for a new chat', async () => {
		hub(409);
		expect(await startThread(payload())).toBeNull();
		expect(notices.noServer).toBe(true);
		expect(calls.some((c) => c.method === 'DELETE' && c.path === '/api/threads/t1')).toBe(true);
	});

	it('clears the notice on the next successful send', async () => {
		notices.noServer = true;
		hub(200);
		expect(await sendInThread('t1', payload())).toBe(true);
		expect(notices.noServer).toBe(false);
	});
});
