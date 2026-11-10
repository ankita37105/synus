// API client for the optional "24/7 Cloud Brain" — a user's own cheap VPS that
// nx-hub provisions (non-obfuscated) to run their agents around the clock.
//
// Wire contract (served by the nx-hub `httpapi` module, backed by the
// `provisioner` module + control.db `vps_nodes(id, user_id, ip, status)`):
//   GET  /api/vps   -> { node: VpsNodeWire | null }   (current node, if any)
//   POST /api/vps   -> VpsNodeWire                     (body: ActivateBody)
//
// The SSH secret (root password or private key) is write-only: it is sent once
// over TLS, used by the provisioner to `docker run` the node image, and is never
// echoed back. The panel holds no plaintext credential after the request
// resolves.

import { getSession } from '../../(auth)/session';

/**
 * Lifecycle of a node, narrowing the raw `vps_nodes.status` string into the
 * states the UI renders as a 3-step progress bar:
 *   connecting  -> step 1 (SSH handshake)
 *   deploying   -> step 2 (pull + docker-run the node image)
 *   activating  -> step 3 (node registering / first healthy heartbeat)
 *   active      -> all steps done; running 24/7
 *   error       -> provisioning failed; `detail` explains why
 */
export type VpsStatus = 'connecting' | 'deploying' | 'activating' | 'active' | 'error';

/** The three provisioning steps, in order. */
export const VPS_STEPS = [
  { key: 'connecting', label: 'Connect', hint: 'Opening a secure SSH session' },
  { key: 'deploying', label: 'Deploy', hint: 'Pulling and starting the node image' },
  { key: 'activating', label: 'Activate', hint: 'Bringing the 24/7 brain online' }
] as const;

/** A VPS node as shown in the UI (never contains the SSH secret). */
export interface VpsNode {
  id: string;
  ip: string;
  /** Normalized lifecycle state. */
  status: VpsStatus;
  /** Optional human-readable detail, shown on error. */
  detail: string;
  /** Creation time (unix seconds). */
  createdAt: number;
}

/** Raw JSON shape on the wire. */
interface VpsNodeWire {
  id: string;
  ip: string;
  status?: string;
  detail?: string;
  created_at?: number;
}

/** Body for POST /api/vps. `secret` is the root password or a private key. */
interface ActivateBody {
  ip: string;
  ssh_port: number;
  secret: string;
}

/** Thrown for a non-2xx response; `message` is safe to show the user. */
export class VpsError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'VpsError';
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
  if (status === 400 || status === 422)
    return 'Those server details look invalid. Please check them and try again.';
  if (status === 409) return 'A cloud brain is already being set up for this account.';
  if (status === 502 || status === 504)
    return "Couldn't reach that server over SSH. Check the IP, port and credential.";
  if (status >= 500) return 'Something went wrong on our side. Please try again.';
  return 'Request failed. Please try again.';
}

async function readError(res: Response): Promise<VpsError> {
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    // no JSON body
  }
  const message =
    data &&
    typeof data === 'object' &&
    'error' in data &&
    typeof (data as { error: unknown }).error === 'string'
      ? (data as { error: string }).error
      : defaultError(res.status);
  return new VpsError(message, res.status);
}

const VALID: readonly VpsStatus[] = ['connecting', 'deploying', 'activating', 'active', 'error'];

function normalizeStatus(s: string | undefined): VpsStatus {
  return VALID.includes(s as VpsStatus) ? (s as VpsStatus) : 'connecting';
}

function normalize(w: VpsNodeWire): VpsNode {
  return {
    id: w.id,
    ip: w.ip,
    status: normalizeStatus(w.status),
    detail: typeof w.detail === 'string' ? w.detail : '',
    createdAt: typeof w.created_at === 'number' ? w.created_at : 0
  };
}

async function request(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init);
  } catch {
    throw new VpsError('Network error — please check your connection and try again.', 0);
  }
}

/** GET /api/vps — the current node for the signed-in user, or null. */
export async function getNode(): Promise<VpsNode | null> {
  const res = await request('/api/vps', { method: 'GET', headers: authHeaders(false) });
  if (res.status === 404) return null;
  if (!res.ok) throw await readError(res);

  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    throw new VpsError('Unexpected response from the server.', res.status);
  }
  const node = (data as { node?: unknown })?.node;
  if (!node || typeof node !== 'object') return null;
  return normalize(node as VpsNodeWire);
}

/** POST /api/vps — start provisioning a node. Returns its initial state. */
export async function activateNode(
  ip: string,
  sshPort: number,
  secret: string
): Promise<VpsNode> {
  const body: ActivateBody = { ip: ip.trim(), ssh_port: sshPort, secret: secret.trim() };
  const res = await request('/api/vps', {
    method: 'POST',
    headers: authHeaders(true),
    body: JSON.stringify(body)
  });
  if (!res.ok) throw await readError(res);
  return normalize((await res.json()) as VpsNodeWire);
}

// ---- Client-side validation helpers (not a substitute for server checks) ----

/** Accepts an IPv4 / IPv6 address or a hostname. */
export function isValidHost(value: string): boolean {
  const v = value.trim();
  if (!v || v.length > 253) return false;
  const ipv4 =
    /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/.test(v);
  const ipv6 = v.includes(':') && /^[0-9a-fA-F:]+$/.test(v);
  const hostname = /^(?=.{1,253}$)([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$/.test(
    v
  );
  return ipv4 || ipv6 || hostname;
}

/** A TCP port in the valid 1–65535 range. */
export function isValidPort(value: number): boolean {
  return Number.isInteger(value) && value >= 1 && value <= 65535;
}

/**
 * Maps a node's status to a step index (0-based) and whether that step is done.
 * `done` is -1 before anything, else the index of the last completed step.
 */
export function stepState(status: VpsStatus): { active: number; done: number; failed: boolean } {
  switch (status) {
    case 'connecting':
      return { active: 0, done: -1, failed: false };
    case 'deploying':
      return { active: 1, done: 0, failed: false };
    case 'activating':
      return { active: 2, done: 1, failed: false };
    case 'active':
      return { active: 3, done: 2, failed: false };
    case 'error':
      return { active: -1, done: -1, failed: true };
  }
}
