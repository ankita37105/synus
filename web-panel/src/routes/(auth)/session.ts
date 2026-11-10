// Session + auth API helpers for the (auth) route group.
//
// The nx-hub `httpapi` module exposes POST /api/login and POST /api/register.
// Both accept `{ email, password }` and, on success, return a bearer token plus
// the authenticated user. We persist the token in localStorage so the SPA (and
// the sync client's WS handshake) can attach it on subsequent requests. Keeping
// the key name and shape here means the dashboard routes read the same contract.

export const SESSION_KEY = 'nexus.session';

/** Mirrors contracts.User on the wire (JSON uses lowercase field names). */
export interface SessionUser {
  id: string;
  email: string;
}

/** Shape returned by /api/login and /api/register on success. */
export interface AuthResponse {
  token: string;
  user: SessionUser;
}

/** Persisted session blob. */
export interface Session {
  token: string;
  user: SessionUser;
}

/** Thrown for a non-2xx auth response; `message` is safe to show the user. */
export class AuthError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'AuthError';
    this.status = status;
  }
}

/** Read the stored session, or null when signed out / unavailable. */
export function getSession(): Session | null {
  if (typeof localStorage === 'undefined') return null;
  const raw = localStorage.getItem(SESSION_KEY);
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as Session;
    if (parsed && typeof parsed.token === 'string' && parsed.user) return parsed;
  } catch {
    // corrupt entry — drop it
    localStorage.removeItem(SESSION_KEY);
  }
  return null;
}

/** Persist a session after a successful login/register. */
export function setSession(session: Session): void {
  if (typeof localStorage === 'undefined') return;
  localStorage.setItem(SESSION_KEY, JSON.stringify(session));
}

/** Clear the stored session (sign out). */
export function clearSession(): void {
  if (typeof localStorage === 'undefined') return;
  localStorage.removeItem(SESSION_KEY);
}

async function post(path: string, body: unknown): Promise<AuthResponse> {
  let res: Response;
  try {
    res = await fetch(path, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(body)
    });
  } catch {
    throw new AuthError('Network error — please check your connection and try again.', 0);
  }

  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    // leave data null; handled below
  }

  if (!res.ok) {
    const message =
      (data && typeof data === 'object' && 'error' in data && typeof (data as { error: unknown }).error === 'string'
        ? (data as { error: string }).error
        : null) ?? defaultError(res.status);
    throw new AuthError(message, res.status);
  }

  const auth = data as Partial<AuthResponse> | null;
  if (!auth || typeof auth.token !== 'string' || !auth.user) {
    throw new AuthError('Unexpected response from the server.', res.status);
  }
  return auth as AuthResponse;
}

function defaultError(status: number): string {
  if (status === 401) return 'Incorrect email or password.';
  if (status === 409) return 'An account with that email already exists.';
  if (status === 400 || status === 422) return 'Please check your details and try again.';
  if (status >= 500) return 'Something went wrong on our side. Please try again.';
  return 'Request failed. Please try again.';
}

/** POST /api/login — authenticate and persist the session. */
export async function login(email: string, password: string): Promise<Session> {
  const res = await post('/api/login', { email, password });
  const session: Session = { token: res.token, user: res.user };
  setSession(session);
  return session;
}

/** POST /api/register — create an account, persist the session. */
export async function register(email: string, password: string): Promise<Session> {
  const res = await post('/api/register', { email, password });
  const session: Session = { token: res.token, user: res.user };
  setSession(session);
  return session;
}

/** Lightweight email check for inline validation (not a substitute for server validation). */
export function isValidEmail(email: string): boolean {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim());
}
