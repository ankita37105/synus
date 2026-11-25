// REST client for the Synus hub. Parses {"error":{"code","message"}} so toasts
// can show the real message.
//
// Auth is cookie-only: the hub sets an HttpOnly SameSite=Strict synus_session cookie on
// login/register and the browser sends it on same-origin requests. No session token is
// ever readable by (or stored in) JavaScript. Every state-changing request carries
// X-Synus-CSRF: 1 (a custom header a cross-site form cannot send).

export const MOCK = import.meta.env.VITE_MOCK === '1';
export const CSRF_HEADER = 'X-Synus-CSRF';

export class ApiError extends Error {
	status: number;
	code: string;
	/** the hub error object (extra fields, e.g. no_server_ready: reason, node_name, cloud_available) */
	data?: Record<string, unknown>;
	constructor(status: number, code: string, message: string, data?: Record<string, unknown>) {
		super(message);
		if (data) this.data = data;
		this.name = 'ApiError';
		this.status = status;
		this.code = code;
	}
}

export type SignOutReason = 'expired' | 'suspended';
let onUnauthorized: ((reason: SignOutReason) => void) | null = null;
export function setUnauthorizedHandler(fn: (reason: SignOutReason) => void) {
	onUnauthorized = fn;
}

type Fetcher = (input: string, init?: RequestInit) => Promise<Response>;
let mockFetch: Fetcher | null = null;

async function getFetch(): Promise<Fetcher> {
	if (MOCK) {
		if (!mockFetch) {
			const m = await import('./mock');
			mockFetch = m.mockFetch;
		}
		return mockFetch;
	}
	return (i, init) => fetch(i, init);
}

export interface RequestOpts {
	method?: string;
	body?: unknown;
	/** multipart upload (the browser sets the boundary header itself) */
	form?: FormData;
	/** Don't trigger the global sign-out handler on 401/suspension (used by login). */
	anonymous?: boolean;
	signal?: AbortSignal;
}

export const INSTALLER_UNAVAILABLE =
	'Server connections are being set up by the Synus team — please try again later.';

/** Replace technical hub errors with something a person can act on. */
export function friendlyMessage(code: string, message: string): string {
	if (code === 'csrf_rejected') return 'This page is out of date. Reload and try again.';
	if (code === 'installer_not_stamped' || /installer is not available/i.test(message))
		return INSTALLER_UNAVAILABLE;
	if (code === 'value_required')
		return 'Re-enter the API key to change the provider, base URL, API style or headers of a key stored on Synus.';
	if (/header/i.test(message) && (code === 'invalid_header' || code === 'forbidden_header' || /credential|authorization|secret|token|api[-_ ]?key|cookie/i.test(message)))
		return 'That header name looks like a credential. Keys go in the API key field; extra headers can only carry non-secret values.';
	return message;
}

export async function request<T = unknown>(path: string, opts: RequestOpts = {}): Promise<T> {
	const headers: Record<string, string> = { Accept: 'application/json' };
	const method = (opts.method ?? (opts.body !== undefined || opts.form ? 'POST' : 'GET')).toUpperCase();
	if (method !== 'GET' && method !== 'HEAD') headers[CSRF_HEADER] = '1';
	const init: RequestInit = {
		method,
		headers,
		credentials: 'same-origin',
		signal: opts.signal ?? null
	};
	if (opts.form) {
		init.body = opts.form;
	} else if (opts.body !== undefined) {
		headers['Content-Type'] = 'application/json';
		init.body = JSON.stringify(opts.body);
	}

	let res: Response;
	try {
		res = await (await getFetch())(path, init);
	} catch (e) {
		if (e instanceof DOMException && e.name === 'AbortError') throw e;
		throw new ApiError(0, 'network', "Can't reach Synus. Check your connection and try again.");
	}

	if (res.status === 204) return undefined as T;
	const text = await res.text();
	let data: unknown = undefined;
	if (text) {
		try {
			data = JSON.parse(text);
		} catch {
			data = undefined;
		}
	}
	if (!res.ok) {
		const rawErr = (data as { error?: unknown } | undefined)?.error;
		// the Phase 4 endpoints answer {"error": "plain message"}; the older ones {"error": {code, message}}
		const err = (typeof rawErr === 'string' ? { message: rawErr } : rawErr) as { code?: string; message?: string } | undefined;
		const code = err?.code ?? `http_${res.status}`;
		if (!opts.anonymous) {
			// 401: missing/revoked session. 403 account_suspended: the account was suspended.
			if (res.status === 401) onUnauthorized?.('expired');
			else if (res.status === 403 && code === 'account_suspended') onUnauthorized?.('suspended');
		}
		const message = friendlyMessage(
			code,
			err?.message ?? (res.statusText || `Request failed (${res.status})`)
		);
		throw new ApiError(res.status, code, message, err && typeof err === "object" ? (err as Record<string, unknown>) : undefined);
	}
	return data as T;
}

/** Download a file through the same session (used where a plain link cannot reach the hub, i.e. mock mode). */
export async function fetchBlob(path: string): Promise<Blob> {
	const res = await (await getFetch())(path, { method: 'GET', credentials: 'same-origin' });
	if (!res.ok) throw new ApiError(res.status, `http_${res.status}`, 'Could not download this file.');
	return res.blob();
}

export function errMessage(e: unknown): string {
	if (e instanceof ApiError) return e.message;
	if (e instanceof Error) return e.message;
	return 'Something went wrong.';
}
