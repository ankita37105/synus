import { describe, it, expect, vi, beforeEach } from 'vitest';
import { ApiError, CSRF_HEADER, errMessage, request, setUnauthorizedHandler } from '$lib/api/client';

function respond(status: number, body?: unknown, raw?: string) {
	const text = raw ?? (body === undefined ? '' : JSON.stringify(body));
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => new Response(status === 204 ? null : text, { status, statusText: 'Status' }))
	);
}
const fail = (p: Promise<unknown>) => p.then(() => null, (e: unknown) => e as ApiError);
const lastInit = () => (fetch as ReturnType<typeof vi.fn>).mock.calls.at(-1)![1] as RequestInit & {
	headers: Record<string, string>;
};

beforeEach(() => {
	setUnauthorizedHandler(() => {});
});

describe('api client error parsing', () => {
	it('parses {"error":{"code","message"}} into ApiError', async () => {
		respond(409, { error: { code: 'email_taken', message: 'That email is already registered.' } });
		const err = (await fail(request('/api/register', { body: {} })))!;
		expect(err).toBeInstanceOf(ApiError);
		expect(err.status).toBe(409);
		expect(err.code).toBe('email_taken');
		expect(err.message).toBe('That email is already registered.');
		expect(errMessage(err)).toBe('That email is already registered.');
	});

	it('falls back to http_<status> when the body is not the error envelope', async () => {
		respond(500, undefined, '<html>boom</html>');
		const err = (await fail(request('/api/me')))!;
		expect(err.code).toBe('http_500');
		expect(err.status).toBe(500);
	});

	it('falls back when error has no code/message', async () => {
		respond(400, { error: {} });
		const err = (await fail(request('/x')))!;
		expect(err.code).toBe('http_400');
		expect(err.message).toBeTruthy();
	});

	it('maps network failures to a friendly status-0 error', async () => {
		vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))));
		const err = (await fail(request('/x')))!;
		expect(err.status).toBe(0);
		expect(err.code).toBe('network');
		expect(err.message).toMatch(/can't reach synus/i);
	});

	it('re-throws aborts untouched', async () => {
		vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new DOMException('x', 'AbortError'))));
		const err = await fail(request('/x'));
		expect(err).toBeInstanceOf(DOMException);
	});

	it('returns undefined for 204 and parsed JSON for 200', async () => {
		respond(204);
		expect(await request('/x', { method: 'DELETE' })).toBeUndefined();
		respond(200, { ok: 1 });
		expect(await request('/x')).toEqual({ ok: 1 });
	});

	it('gives csrf_rejected a human message', async () => {
		respond(403, { error: { code: 'csrf_rejected', message: 'csrf' } });
		const err = (await fail(request('/api/x', { method: 'POST', body: {} })))!;
		expect(err.code).toBe('csrf_rejected');
		expect(err.message).toMatch(/reload/i);
	});
});

describe('session handling (401 / suspension -> sign out)', () => {
	it('401 triggers the unauthorized handler unless anonymous', async () => {
		const h = vi.fn();
		setUnauthorizedHandler(h);
		respond(401, { error: { code: 'unauthorized', message: 'nope' } });
		await fail(request('/api/me'));
		expect(h).toHaveBeenCalledTimes(1);
		expect(h).toHaveBeenCalledWith('expired');
		await fail(request('/api/login', { body: {}, anonymous: true }));
		expect(h).toHaveBeenCalledTimes(1);
	});

	it('403 account_suspended signs out with the suspended reason; other 403s do not', async () => {
		const h = vi.fn();
		setUnauthorizedHandler(h);
		respond(403, { error: { code: 'account_suspended', message: 'suspended' } });
		await fail(request('/api/me'));
		expect(h).toHaveBeenCalledWith('suspended');
		h.mockClear();
		respond(403, { error: { code: 'forbidden', message: 'admins only' } });
		await fail(request('/api/admin/stats'));
		expect(h).not.toHaveBeenCalled();
		// a failed login for a suspended account must not run the sign-out handler
		respond(403, { error: { code: 'account_suspended', message: 'suspended' } });
		await fail(request('/api/login', { body: {}, anonymous: true }));
		expect(h).not.toHaveBeenCalled();
	});
});

describe('cookie auth + CSRF', () => {
	it('sends the CSRF header on every non-GET (including bodyless POST/DELETE) and never on GET', async () => {
		respond(200, {});
		await request('/api/x');
		expect(lastInit().headers[CSRF_HEADER]).toBeUndefined();
		for (const method of ['POST', 'PUT', 'PATCH', 'DELETE']) {
			respond(200, {});
			await request('/api/x', { method });
			expect(lastInit().method).toBe(method);
			expect(lastInit().headers[CSRF_HEADER], method).toBe('1');
		}
		respond(200, {});
		await request('/api/x', { body: { a: 1 } }); // implicit POST
		expect(lastInit().method).toBe('POST');
		expect(lastInit().headers[CSRF_HEADER]).toBe('1');
		expect(CSRF_HEADER).toBe('X-Synus-CSRF');
	});

	it('uses the same-origin cookie and sends no Authorization header', async () => {
		localStorage.setItem('synus.session', 'legacy-token'); // even if one were lying around
		respond(200, {});
		await request('/api/x', { body: { a: 1 } });
		const init = lastInit();
		expect(init.credentials).toBe('same-origin');
		expect(Object.keys(init.headers).map((h) => h.toLowerCase())).not.toContain('authorization');
		expect(init.headers['Content-Type']).toBe('application/json');
		expect(init.body).toBe('{"a":1}');
	});

	it('never writes anything to localStorage while talking to the API', async () => {
		localStorage.clear();
		respond(200, { token: 'secret-session-token', user: { id: 'u' } });
		await request('/api/login', { body: { email: 'a@b.c', password: 'pw' }, anonymous: true });
		expect(localStorage.length).toBe(0);
		expect(JSON.stringify({ ...localStorage })).not.toContain('secret-session-token');
	});

	it('errMessage handles unknown values', () => {
		expect(errMessage('x')).toBe('Something went wrong.');
		expect(errMessage(new Error('plain'))).toBe('plain');
	});
});

describe('friendly error messages', () => {
	const FRIENDLY = 'Server connections are being set up by the Synus team — please try again later.';

	it('installer_not_stamped hides the technical message', async () => {
		respond(503, { error: { code: 'installer_not_stamped', message: 'installer not stamped: run stamp-installer.sh' } });
		const err = (await fail(request('/api/nodes/join-token', { body: {} })))!;
		expect(err.code).toBe('installer_not_stamped');
		expect(err.message).toBe(FRIENDLY);
		expect(errMessage(err)).toBe(FRIENDLY);
	});

	it('"installer is not available" is friendly whatever the code', async () => {
		respond(500, { error: { code: 'internal', message: 'The installer is not available.' } });
		const err = (await fail(request('/api/nodes', { body: {} })))!;
		expect(err.message).toBe(FRIENDLY);
	});

	it('other messages (e.g. no_server_available) pass through untouched', async () => {
		respond(409, { error: { code: 'no_server_available', message: 'Connect a server in Settings → Servers' } });
		const err = (await fail(request('/api/threads/t/messages', { body: {} })))!;
		expect(err.code).toBe('no_server_available');
		expect(err.status).toBe(409);
		expect(err.message).toBe('Connect a server in Settings → Servers');
	});
});
