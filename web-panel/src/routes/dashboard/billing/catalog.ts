// Product catalogue + money formatting for the billing page.
//
// Products are a thin client-side catalogue (like providers.ts) for rendering;
// the server (control.db + the gateway it talks to) is the source of truth for
// price and the credits actually granted when an order settles. `priceMicroUSD`
// and `grantsMicroUSD` here are what we advertise, echoed back on the order.
//
// Two kinds:
//   • pack — a one-time prepaid top-up of the credit balance.
//   • pass — a bigger-bonus top-up. The server currently bills it once per
//            purchase (no recurring charge); NOT a consumer-account
//            subscription proxy.

import type { Gateway } from './billing';
import { MICRO_PER_USD } from './billing';

export type ProductKind = 'pack' | 'pass';

export interface Product {
  /** Stable id sent to POST /api/billing/checkout. */
  id: string;
  kind: ProductKind;
  /** Display name, e.g. "Starter". */
  name: string;
  /** One-line description. */
  blurb: string;
  /** Advertised price in micro-USD (1 USD = 1_000_000). */
  priceMicroUSD: number;
  /** Credit granted in micro-USD (once per purchase). */
  grantsMicroUSD: number;
  /** Optional highlight tag, e.g. "Best value". */
  tag?: string;
  /** When true, render as the emphasised card. */
  featured?: boolean;
}

/** 1 USD → micro-USD helper, for readable catalogue entries. */
const usd = (n: number): number => Math.round(n * MICRO_PER_USD);

/** One-time prepaid credit packs. Pay once, credits never expire. */
export const CREDIT_PACKS: readonly Product[] = [
  {
    id: 'pack_starter',
    kind: 'pack',
    name: 'Starter',
    blurb: 'Enough to kick the tyres across a few models.',
    priceMicroUSD: usd(5),
    grantsMicroUSD: usd(5)
  },
  {
    id: 'pack_plus',
    kind: 'pack',
    name: 'Plus',
    blurb: 'A month of steady chatting and small agent runs.',
    priceMicroUSD: usd(20),
    grantsMicroUSD: usd(22),
    tag: '+10% bonus',
    featured: true
  },
  {
    id: 'pack_pro',
    kind: 'pack',
    name: 'Pro',
    blurb: 'For heavier sub-agent fan-out and long sessions.',
    priceMicroUSD: usd(50),
    grantsMicroUSD: usd(57.5),
    tag: '+15% bonus'
  }
] as const;

/** Passes: billed once per purchase (no auto-renewal), with a larger bonus. */
export const MONTHLY_PASSES: readonly Product[] = [
  {
    id: 'pass_lite',
    kind: 'pass',
    name: 'Lite pass',
    blurb: 'A bonus top-up so you never hit zero mid-task. Billed once.',
    priceMicroUSD: usd(10),
    grantsMicroUSD: usd(11)
  },
  {
    id: 'pass_studio',
    kind: 'pass',
    name: 'Studio pass',
    blurb: 'Best bonus rate for always-on agents. Billed once.',
    priceMicroUSD: usd(40),
    grantsMicroUSD: usd(48),
    tag: '+20% bonus',
    featured: true
  }
] as const;

// ---- Gateways --------------------------------------------------------------

export interface GatewayInfo {
  id: Gateway;
  label: string;
  /** Payment methods summary shown under the label. */
  methods: string;
  /** Short monochrome glyph used as the gateway avatar. */
  glyph: string;
  /** Static default; the checkout modal overrides this from the server. */
  available: boolean;
}

/** Supported gateways. Real availability comes from GET /api/billing/gateways. */
export const GATEWAYS: readonly GatewayInfo[] = [
  { id: 'razorpay', label: 'Razorpay', methods: 'UPI, cards, net-banking', glyph: 'RP', available: false },
  { id: 'nowpayments', label: 'NOWPayments', methods: 'Crypto: BTC, ETH, USDT and more', glyph: 'NP', available: false }
] as const;

// ---- Formatting ------------------------------------------------------------

/**
 * Format a micro-USD amount as a USD string. Shows cents for whole-ish amounts
 * and up to 4 decimals for sub-dollar balances so small credit is still legible.
 */
export function formatUsd(microUSD: number): string {
  const dollars = microUSD / MICRO_PER_USD;
  const fractionDigits = dollars !== 0 && Math.abs(dollars) < 1 ? 4 : 2;
  return dollars.toLocaleString('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: fractionDigits
  });
}

/** Credit granted by a product, as a "$X credit" label. */
export function formatGrant(product: Product): string {
  return formatUsd(product.grantsMicroUSD);
}

/** Bonus credit a product adds over its price (micro-USD); 0 when none. */
export function bonusMicroUSD(product: Product): number {
  return Math.max(0, product.grantsMicroUSD - product.priceMicroUSD);
}

/** Relative creation/update time like "just now", "3h ago", "Apr 12". */
export function formatWhen(unixSeconds: number): string {
  if (!unixSeconds) return '';
  const then = unixSeconds * 1000;
  const diff = Date.now() - then;
  const min = 60_000;
  const hr = 60 * min;
  const day = 24 * hr;
  if (diff < min) return 'just now';
  if (diff < hr) return `${Math.floor(diff / min)}m ago`;
  if (diff < day) return `${Math.floor(diff / hr)}h ago`;
  if (diff < 7 * day) return `${Math.floor(diff / day)}d ago`;
  return new Date(then).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
}
