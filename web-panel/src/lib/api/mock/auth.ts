// Mock auth: PBKDF2 password hashes (stand-in for the hub's hash), the session cookie, register /
// login / logout / me, and the user's agent profile (name + avatar, part of onboarding).
import { sha256Hex } from '$lib/crypto/seal';
import { S, save, rid, json, fail, type MockSession, type MockUser } from './state';
import { route } from './router';
import type { User } from '../types';
import { syncDefaultFromAgent } from './bots';

export const pubUser = (u: MockUser): User => ({
	id: u.id,
	email: u.email,
	name: u.name,
	created_at: u.created_at,
	is_admin: u.is_admin
});

// ---- passwords (PBKDF2, stand-in for the hub's hash) and the session cookie ----
const b64 = (a: Uint8Array) => btoa(String.fromCharCode(...a));
const unb64 = (t: string) => Uint8Array.from(atob(t), (c) => c.charCodeAt(0));
const ITER = 60_000;
async function pbkdf2(pw: string, salt: Uint8Array) {
	const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(pw), 'PBKDF2', false, ['deriveBits']);
	const bits = await crypto.subtle.deriveBits(
		{ name: 'PBKDF2', hash: 'SHA-256', salt: salt as BufferSource, iterations: ITER },
		key,
		256
	);
	return new Uint8Array(bits);
}
export async function hashPassword(pw: string): Promise<string> {
	const salt = crypto.getRandomValues(new Uint8Array(16));
	return `pbkdf2$${ITER}$${b64(salt)}$${b64(await pbkdf2(pw, salt))}`;
}
export async function verifyPassword(pw: string, stored: string): Promise<boolean> {
	const [, , salt, hash] = stored.split('$');
	if (!salt || !hash) return false;
	const got = await pbkdf2(pw, unb64(salt));
	const want = unb64(hash);
	let diff = got.length ^ want.length;
	for (let i = 0; i < got.length; i++) diff |= got[i]! ^ (want[i] ?? 0);
	return diff === 0;
}

const COOKIE = 'synus_session';
const readCookie = (): string | null => {
	const m = document.cookie.match(new RegExp(`(?:^|; )${COOKIE}=([^;]*)`));
	return m ? decodeURIComponent(m[1] as string) : null;
};
const setCookie = (t: string) => {
	document.cookie = `${COOKIE}=${encodeURIComponent(t)}; Path=/; SameSite=Strict; Max-Age=2592000`;
};
export const clearCookie = () => {
	document.cookie = `${COOKIE}=; Path=/; SameSite=Strict; Max-Age=0`;
};

export async function authenticate(): Promise<{ user: MockUser; session: MockSession } | null> {
	const token = readCookie();
	if (!token) return null;
	const h = await sha256Hex(token);
	const session = S.sessions.find((x) => x.token_hash === h);
	const user = session && S.users.find((x) => x.id === session.user_id);
	return session && user ? { user, session } : null;
}

const onboarding = (uid: string) => ({
	has_model: S.secrets.some((s) => s.user_id === uid && s.kind === 'model'),
	has_node: S.nodes.some((n) => n.user_id === uid && n.status === 'online'),
	has_agent_name: !!S.agents[uid]?.name
});

async function newSession(u: MockUser) {
	const token = `mock_${rid('tok')}${rid('x')}${rid('y')}`;
	const now = Date.now();
	S.sessions.push({
		id: rid('ses'),
		user_id: u.id,
		token_hash: await sha256Hex(token),
		created_at: now,
		last_seen_at: now,
		user_agent: navigator.userAgent
	});
	setCookie(token); // the hub does this with an HttpOnly cookie
	save();
	// The hub's body also carries `token` for scripts; the web app ignores it.
	return json(200, { token, user: pubUser(u) });
}

/** health, register, login, logout, me, and GET/PUT /api/agent (the agent's name and avatar) */
export function registerAuthRoutes() {
	route('GET', '/api/health', false, () => json(200, { ok: true, version: 'mock' }));

	route('POST', '/api/register', false, async ({ body }) => {
		const email = String(body.email ?? '').trim().toLowerCase();
		if (!/^\S+@\S+\.\S+$/.test(email)) return fail(400, 'invalid_email', 'Enter a valid email address.');
		const pw = String(body.password ?? '');
		if (pw.length < 8 || pw.length > 72) return fail(400, 'weak_password', 'Password must be at least 8 characters.');
		if (S.users.some((u) => u.email === email)) return fail(409, 'email_taken', 'An account with this email already exists.');
		const u: MockUser = {
			id: rid('usr'),
			email,
			name: String(body.name || email.split('@')[0]),
			password_hash: await hashPassword(pw),
			created_at: new Date().toISOString(),
			is_admin: S.users.length === 0, // first account ever registered
			suspended: false
		};
		S.users.push(u);
		S.rules[u.id] = [
			{ id: rid('rule'), action: 'Read and write files in my projects folder', mode: 'auto' },
			{ id: rid('rule'), action: 'Install packages with npm, pip or apt', mode: 'ask' },
			{ id: rid('rule'), action: 'Spend money or place orders', mode: 'hand_off' }
		];
		return newSession(u);
	});
	route('POST', '/api/login', false, async ({ body }) => {
		const email = String(body.email ?? '').trim().toLowerCase();
		const u = S.users.find((x) => x.email === email);
		if (!u || !(await verifyPassword(String(body.password ?? ''), u.password_hash)))
			return fail(401, 'invalid_credentials', 'Email or password is incorrect.');
		if (u.suspended) return fail(403, 'account_suspended', 'This account has been suspended.');
		return newSession(u);
	});
	route('POST', '/api/logout', true, ({ sid }) => {
		S.sessions = S.sessions.filter((x) => x.id !== sid);
		clearCookie();
		save();
		return json(204);
	});
	route('GET', '/api/me', true, ({ uid }) => {
		const u = S.users.find((x) => x.id === uid);
		return u ? json(200, { user: pubUser(u), onboarding: onboarding(uid), bots_enabled: true }) : fail(401, 'unauthorized', 'Please log in.');
	});
	route('GET', '/api/agent', true, ({ uid }) => json(200, S.agents[uid] ?? { name: '', avatar: { shape: 'orb', color: '#2f7bff' } }));
	route('PUT', '/api/agent', true, ({ uid, body }) => {
		const name = String(body.name ?? '').trim();
		if (!name) return fail(400, 'invalid_name', 'Give your agent a name.');
		S.agents[uid] = { name, avatar: body.avatar };
		save();
		syncDefaultFromAgent(uid);
		return json(200, S.agents[uid]);
	});
}
