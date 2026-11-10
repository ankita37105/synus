// API client for the BYOK / Nexus key vault.
//
// Wire contract (served by the nx-hub `httpapi` module, mirrors contracts.APIKey
// with lowercase JSON field names):
//   GET    /api/keys           -> { keys: StoredKeyWire[] }   (secrets never returned)
//   POST   /api/keys           -> StoredKeyWire               (body: NewKeyBody)
//   DELETE /api/keys/:id        -> 204 No Content
//
// Secrets are write-only: the server stores them encrypted (control.db
// `api_keys.enc_secret`) and only ever echoes a masked `last4` back. The panel
// therefore never holds a plaintext key after the add request resolves.

import { getSession } from '../../(auth)/session';

export type KeyKind = 'byok' | 'nexus';

/** A stored key as shown in the UI (never contains the secret). */
export interface StoredKey {
  id: string;
  kind: KeyKind;
  /** Provider id for BYOK keys, or "nexus" for a purchased wholesale key. */
  provider: string;
  /** Last 4 characters of the secret, for recognition. May be empty. */
  last4: string;
  /** Creation time (unix seconds). */
  createdAt: number;
}

/** Raw JSON shape on the wire. */
interface StoredKeyWire {
  id: string;
  kind: KeyKind;
  provider: string;
  last4?: string;
  created_at?: number;
}

/** Body for POST /api/keys. `provider` is omitted for Nexus keys. */
interface NewKeyBody {
  kind: KeyKind;
  provider?: string;
  secret: string;
}

/** Thrown for a non-2xx response; `message` is safe to show the user. */
export class KeyError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'KeyError';
    this.status = status;
  }
}

function authHeaders(json: boolean): HeadersInit {
  const headers: Record<string, string> = {};
  const session = getSession();
  if (session) headers['authorization'] = `Bearer ${session.token}`;
  if (json) headers['content-type'] = 'application/json';
  return headers;
}

function defaultError(status: number): string {
  if (status === 401) return 'Your session has expired. Please sign in again.';
  if (status === 403) return 'You are not allowed to do that.';
  if (status === 404) return 'That key no longer exists.';
  if (status === 409) return 'That key is already saved.';
  if (status === 400 || status === 422) return 'That key looks invalid. Please check it and try again.';
  if (status >= 500) return 'Something went wrong on our side. Please try again.';
  return 'Request failed. Please try again.';
}

async function readError(res: Response): Promise<KeyError> {
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    // no JSON body
  }
  const message =
    data && typeof data === 'object' && 'error' in data && typeof (data as { error: unknown }).error === 'string'
      ? (data as { error: string }).error
      : defaultError(res.status);
  return new KeyError(message, res.status);
}

function normalize(w: StoredKeyWire): StoredKey {
  return {
    id: w.id,
    kind: w.kind,
    provider: w.provider,
    last4: w.last4 ?? '',
    createdAt: typeof w.created_at === 'number' ? w.created_at : 0
  };
}

async function request(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init);
  } catch {
    throw new KeyError('Network error — please check your connection and try again.', 0);
  }
}

/** GET /api/keys — list the signed-in user's stored keys (masked). */
export async function listKeys(): Promise<StoredKey[]> {
  const res = await request('/api/keys', { method: 'GET', headers: authHeaders(false) });
  if (!res.ok) throw await readError(res);

  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    throw new KeyError('Unexpected response from the server.', res.status);
  }
  const keys = (data as { keys?: unknown })?.keys;
  if (!Array.isArray(keys)) return [];
  return keys.map((k) => normalize(k as StoredKeyWire));
}

/** POST /api/keys — save a BYOK provider key. Returns the masked stored key. */
export async function addProviderKey(provider: string, secret: string): Promise<StoredKey> {
  const body: NewKeyBody = { kind: 'byok', provider, secret: secret.trim() };
  const res = await request('/api/keys', {
    method: 'POST',
    headers: authHeaders(true),
    body: JSON.stringify(body)
  });
  if (!res.ok) throw await readError(res);
  return normalize((await res.json()) as StoredKeyWire);
}

/** POST /api/keys — apply a purchased Nexus wholesale key (kind "nexus"). */
export async function applyNexusKey(secret: string): Promise<StoredKey> {
  const body: NewKeyBody = { kind: 'nexus', secret: secret.trim() };
  const res = await request('/api/keys', {
    method: 'POST',
    headers: authHeaders(true),
    body: JSON.stringify(body)
  });
  if (!res.ok) throw await readError(res);
  return normalize((await res.json()) as StoredKeyWire);
}

/** DELETE /api/keys/:id — remove a stored key. */
export async function deleteKey(id: string): Promise<void> {
  const res = await request(`/api/keys/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: authHeaders(false)
  });
  if (!res.ok && res.status !== 404) throw await readError(res);
}
