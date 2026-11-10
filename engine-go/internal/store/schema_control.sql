-- control.db — platform-wide state. One file for the whole deployment.
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS users(
  id         TEXT PRIMARY KEY,
  email      TEXT UNIQUE NOT NULL,
  pw_hash    TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credits(
  user_id          TEXT PRIMARY KEY REFERENCES users(id),
  balance_microusd INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS api_keys(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id),
  kind       TEXT NOT NULL,            -- 'byok' | 'nexus'
  provider   TEXT NOT NULL,            -- 'openai' | 'anthropic' | 'openrouter' | ...
  enc_secret BLOB NOT NULL,            -- AES-GCM sealed
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_keys_user ON api_keys(user_id, provider);

CREATE TABLE IF NOT EXISTS usage(
  id            TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES users(id),
  model         TEXT NOT NULL,
  in_tok        INTEGER NOT NULL,
  out_tok       INTEGER NOT NULL,
  cost_microusd INTEGER NOT NULL,
  at            INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_usage_user ON usage(user_id, at);

CREATE TABLE IF NOT EXISTS vps_nodes(
  id      TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  ip      TEXT NOT NULL,
  status  TEXT NOT NULL              -- 'provisioning' | 'online' | 'offline'
);

-- Payment orders. Created by POST /api/billing/checkout, settled ONLY by a
-- signature-verified provider webhook (Razorpay / NOWPayments). The credit
-- amount and price are fixed server-side at creation; webhooks never decide
-- how much credit to grant.
CREATE TABLE IF NOT EXISTS payment_orders(
  id                  TEXT PRIMARY KEY,           -- ours, e.g. ord_xxx (sent to provider as reference)
  user_id             TEXT NOT NULL REFERENCES users(id),
  provider            TEXT NOT NULL,              -- 'razorpay' | 'nowpayments'
  provider_ref        TEXT,                       -- payment link id / invoice id
  product_id          TEXT NOT NULL DEFAULT '',
  credit_microusd     INTEGER NOT NULL,           -- credit granted when paid
  price_minor         INTEGER NOT NULL,           -- what the buyer pays, minor units of currency
  currency            TEXT NOT NULL,              -- 'INR' | 'USD' | ...
  status              TEXT NOT NULL,              -- 'pending' | 'paid' | 'failed' | 'expired'
  provider_payment_id TEXT,
  checkout_url        TEXT,
  created_at          INTEGER NOT NULL,
  paid_at             INTEGER
);
CREATE INDEX IF NOT EXISTS idx_orders_user ON payment_orders(user_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_provider_ref
  ON payment_orders(provider, provider_ref) WHERE provider_ref IS NOT NULL;
