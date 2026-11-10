// API client for the billing surface: credit balance, prepaid credit packs /
// monthly passes (billed once per purchase for now), and the account's generated
// virtual Nexus key. Payments run through Razorpay (INR) or NOWPayments (crypto).
//
// Revenue model (see docs/ARCHITECTURE.md): BYOK + a metered wholesale gateway.
// Users top up a prepaid credit balance; the gateway debits `credits` per
// request and writes `usage`. There is no subscription proxying of consumer
// accounts — a "pass" here is simply a bonus prepaid top-up, billed once.
//
// Wire contract (served by the nx-hub `httpapi` module, backed by control.db
// `credits(user_id, balance_microusd)` and `api_keys(kind='nexus')`):
//   GET  /api/billing/balance   -> { balance_microusd, updated_at? }
//   GET  /api/billing/key       -> { last4?, created_at? }          (never the secret)
//   POST /api/billing/key       -> { key, last4, created_at }       (secret, shown once)
//   POST /api/billing/checkout  -> { order_id, gateway, status, checkout_url? }
//
// Money is carried as integer micro-USD end-to-end (1 USD = 1_000_000 µUSD),
// matching contracts.Usage.CostMicroUSD — no floats cross the wire.

import { getSession } from '../../(auth)/session';

export const MICRO_PER_USD = 1_000_000;

/** The signed-in user's prepaid credit balance. */
export interface Balance {
  /** Remaining credit in micro-USD (1 USD = 1_000_000). */
  microUSD: number;
  /** Unix seconds the balance last changed, or 0 if unknown. */
  updatedAt: number;
}

/** The account's generated virtual key (sk-nexus-…), as shown in the UI. */
export interface VirtualKey {
  /**
   * The full secret. Present ONLY in the response to a generate/rotate call,
   * so it can be shown once; a plain fetch never returns it.
   */
  secret?: string;
  /** Last 4 characters, for recognition between sessions. May be empty. */
  last4: string;
  /** Creation time (unix seconds), or 0 when no key exists yet. */
  createdAt: number;
  /** True once a key exists for the account. */
  exists: boolean;
}

/** Payment gateway chosen at checkout. */
export type Gateway = 'razorpay' | 'nowpayments';

/** Result of starting a checkout for a product. */
export interface Checkout {
  orderId: string;
  gateway: Gateway;
  /** Server-side order state, e.g. "pending" | "completed". */
  status: string;
  /** Hosted checkout URL to send the buyer to, when the gateway uses one. */
  checkoutUrl?: string;
  /** Dev free-credits mode only: credit granted immediately (micro-USD). */
  grantedMicroUSD?: number;
  /** Dev free-credits mode only: balance after the grant (micro-USD). */
  balanceMicroUSD?: number;
}

/** Gateway availability as reported by the server. */
export interface GatewayStatus {
  id: Gateway;
  enabled: boolean;
  currency: string;
}

export interface GatewayList {
  gateways: GatewayStatus[];
  /** Dev mode: checkout grants credit without taking payment. */
  devFreeCredits: boolean;
}

export type OrderStatus = 'pending' | 'paid' | 'failed' | 'expired';

/** A purchase order, as listed in "Recent orders". */
export interface Order {
  id: string;
  gateway: Gateway;
  productId: string;
  status: OrderStatus;
  creditMicroUSD: number;
  /** Price in minor currency units (e.g. paise, cents). */
  priceMinor: number;
  currency: string;
  checkoutUrl?: string;
  /** Unix seconds. */
  createdAt: number;
  /** Unix seconds, or 0 when unpaid. */
  paidAt: number;
}

// ---- Raw wire shapes (lowercase/snake_case JSON) ---------------------------

interface BalanceWire {
  balance_microusd?: number;
  updated_at?: number;
}

interface VirtualKeyWire {
  key?: string;
  last4?: string;
  created_at?: number;
}

interface CheckoutWire {
  order_id?: string;
  gateway?: string;
  status?: string;
  checkout_url?: string;
  granted_microusd?: number;
  balance_microusd?: number;
}

interface GatewaysWire {
  gateways?: { id?: string; enabled?: boolean; currency?: string }[];
  dev_free_credits?: boolean;
}

interface OrderWire {
  id?: string;
  gateway?: string;
  product_id?: string;
  status?: string;
  credit_microusd?: number;
  price_minor?: number;
  currency?: string;
  checkout_url?: string;
  created_at?: number;
  paid_at?: number;
}

interface CheckoutBody {
  product_id: string;
  gateway: Gateway;
}

/** Thrown for a non-2xx response; `message` is safe to show the user. */
export class BillingError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'BillingError';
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
  if (status === 404) return 'That is not available right now.';
  if (status === 409) return 'That request conflicts with your current billing state.';
  if (status === 402) return 'Payment is required to continue.';
  if (status === 400 || status === 422) return 'That request looks invalid. Please try again.';
  if (status === 429) return 'Too many requests — please wait a moment and try again.';
  if (status >= 500) return 'Something went wrong on our side. Please try again.';
  return 'Request failed. Please try again.';
}

async function readError(res: Response): Promise<BillingError> {
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    // no JSON body
  }
  let message = defaultError(res.status);
  if (data && typeof data === 'object' && 'error' in data) {
    const err = (data as { error: unknown }).error;
    if (typeof err === 'string' && err) {
      message = err;
    } else if (err && typeof err === 'object' && 'message' in err) {
      const m = (err as { message: unknown }).message;
      if (typeof m === 'string' && m) message = m;
    }
  }
  return new BillingError(message, res.status);
}

async function request(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init);
  } catch {
    throw new BillingError('Network error — please check your connection and try again.', 0);
  }
}

async function readJson(res: Response): Promise<unknown> {
  try {
    return await res.json();
  } catch {
    throw new BillingError('Unexpected response from the server.', res.status);
  }
}

// ---- Endpoints -------------------------------------------------------------

/** GET /api/billing/balance — the signed-in user's prepaid credit balance. */
export async function getBalance(): Promise<Balance> {
  const res = await request('/api/billing/balance', { method: 'GET', headers: authHeaders(false) });
  if (!res.ok) throw await readError(res);
  const w = (await readJson(res)) as BalanceWire;
  return {
    microUSD: typeof w.balance_microusd === 'number' ? w.balance_microusd : 0,
    updatedAt: typeof w.updated_at === 'number' ? w.updated_at : 0
  };
}

function normalizeKey(w: VirtualKeyWire): VirtualKey {
  const last4 = typeof w.last4 === 'string' ? w.last4 : '';
  const createdAt = typeof w.created_at === 'number' ? w.created_at : 0;
  return {
    secret: typeof w.key === 'string' ? w.key : undefined,
    last4,
    createdAt,
    exists: Boolean(w.key) || last4.length > 0 || createdAt > 0
  };
}

/**
 * GET /api/billing/key — the account's virtual key, masked. Returns a key with
 * `exists === false` when none has been generated yet.
 */
export async function getVirtualKey(): Promise<VirtualKey> {
  const res = await request('/api/billing/key', { method: 'GET', headers: authHeaders(false) });
  if (res.status === 404) return { last4: '', createdAt: 0, exists: false };
  if (!res.ok) throw await readError(res);
  return normalizeKey((await readJson(res)) as VirtualKeyWire);
}

/**
 * POST /api/billing/key — generate a new virtual key (or rotate the existing
 * one). The full `secret` is returned exactly once; show it immediately.
 */
export async function generateVirtualKey(): Promise<VirtualKey> {
  const res = await request('/api/billing/key', { method: 'POST', headers: authHeaders(false) });
  if (!res.ok) throw await readError(res);
  return normalizeKey((await readJson(res)) as VirtualKeyWire);
}

/**
 * POST /api/billing/checkout — start a purchase for a product through a gateway.
 * Returns the order plus, when the gateway is hosted, a URL to send the buyer to.
 */
export async function startCheckout(productId: string, gateway: Gateway): Promise<Checkout> {
  const body: CheckoutBody = { product_id: productId, gateway };
  const res = await request('/api/billing/checkout', {
    method: 'POST',
    headers: authHeaders(true),
    body: JSON.stringify(body)
  });
  if (!res.ok) throw await readError(res);
  const w = (await readJson(res)) as CheckoutWire;
  if (!w.order_id || typeof w.order_id !== 'string') {
    throw new BillingError('The order could not be created. Please try again.', res.status);
  }
  return {
    orderId: w.order_id,
    gateway: (w.gateway as Gateway) ?? gateway,
    status: typeof w.status === 'string' ? w.status : 'pending',
    checkoutUrl: typeof w.checkout_url === 'string' && w.checkout_url ? w.checkout_url : undefined,
    grantedMicroUSD: typeof w.granted_microusd === 'number' ? w.granted_microusd : undefined,
    balanceMicroUSD: typeof w.balance_microusd === 'number' ? w.balance_microusd : undefined
  };
}

function isGateway(v: unknown): v is Gateway {
  return v === 'razorpay' || v === 'nowpayments';
}

/** GET /api/billing/gateways — which gateways the server has configured. */
export async function fetchGateways(): Promise<GatewayList> {
  const res = await request('/api/billing/gateways', { method: 'GET', headers: authHeaders(false) });
  if (!res.ok) throw await readError(res);
  const w = (await readJson(res)) as GatewaysWire;
  const gateways: GatewayStatus[] = [];
  for (const g of Array.isArray(w.gateways) ? w.gateways : []) {
    if (!g || !isGateway(g.id)) continue;
    gateways.push({
      id: g.id,
      enabled: g.enabled === true,
      currency: typeof g.currency === 'string' ? g.currency : ''
    });
  }
  return { gateways, devFreeCredits: w.dev_free_credits === true };
}

function normalizeOrder(w: OrderWire): Order | null {
  if (typeof w.id !== 'string' || !w.id || !isGateway(w.gateway)) return null;
  const status: OrderStatus =
    w.status === 'paid' || w.status === 'failed' || w.status === 'expired' ? w.status : 'pending';
  return {
    id: w.id,
    gateway: w.gateway,
    productId: typeof w.product_id === 'string' ? w.product_id : '',
    status,
    creditMicroUSD: typeof w.credit_microusd === 'number' ? w.credit_microusd : 0,
    priceMinor: typeof w.price_minor === 'number' ? w.price_minor : 0,
    currency: typeof w.currency === 'string' ? w.currency : '',
    checkoutUrl: typeof w.checkout_url === 'string' && w.checkout_url ? w.checkout_url : undefined,
    createdAt: typeof w.created_at === 'number' ? w.created_at : 0,
    paidAt: typeof w.paid_at === 'number' ? w.paid_at : 0
  };
}

/** GET /api/billing/orders — the user's orders, newest first as served. */
export async function listOrders(): Promise<Order[]> {
  const res = await request('/api/billing/orders', { method: 'GET', headers: authHeaders(false) });
  if (!res.ok) throw await readError(res);
  const w = (await readJson(res)) as { orders?: OrderWire[] };
  const out: Order[] = [];
  for (const o of Array.isArray(w.orders) ? w.orders : []) {
    const n = o && typeof o === 'object' ? normalizeOrder(o) : null;
    if (n) out.push(n);
  }
  return out;
}

/** GET /api/billing/orders/{id} — a single order; throws BillingError(404) if unknown. */
export async function getOrder(id: string): Promise<Order> {
  const res = await request(`/api/billing/orders/${encodeURIComponent(id)}`, {
    method: 'GET',
    headers: authHeaders(false)
  });
  if (!res.ok) throw await readError(res);
  const order = normalizeOrder((await readJson(res)) as OrderWire);
  if (!order) throw new BillingError('Unexpected response from the server.', res.status);
  return order;
}
