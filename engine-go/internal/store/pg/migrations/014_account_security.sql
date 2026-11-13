-- +goose Up
-- Account security (docs/specs/PVAULT-API.md section 11).
CREATE TABLE account_email (
  user_id       text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  email         text NOT NULL DEFAULT '',          -- verified address ('' until verified)
  verified_at   timestamptz,
  pending_email text NOT NULL DEFAULT '',
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE account_otps (
  id         text PRIMARY KEY,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose    text NOT NULL,                        -- email_verify | reverify | enroll
  target     text NOT NULL DEFAULT '',
  code_hash  text NOT NULL,
  attempts   integer NOT NULL DEFAULT 0,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX account_otps_user_idx ON account_otps (user_id, purpose, created_at DESC);
CREATE TABLE account_totp (
  user_id      text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret_enc   bytea NOT NULL,                     -- hub-sealed blob (AAD "account_totp|"+user_id)
  confirmed_at timestamptz,
  last_step    bigint NOT NULL DEFAULT 0,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE account_backup_codes (
  user_id   text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash text NOT NULL,
  used_at   timestamptz,
  PRIMARY KEY (user_id, code_hash)
);
CREATE TABLE account_passkeys (
  user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id           text NOT NULL,                      -- credential id, B64
  name         text NOT NULL,
  public_key   bytea NOT NULL,
  sign_count   bigint NOT NULL DEFAULT 0,
  transports   text NOT NULL DEFAULT '[]',
  aaguid       text NOT NULL DEFAULT '',
  prf          boolean NOT NULL DEFAULT false,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  PRIMARY KEY (user_id, id)
);
CREATE TABLE account_challenges (                  -- WebAuthn ceremony state (short-lived)
  id         text PRIMARY KEY,
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       text NOT NULL,                        -- passkey_register | passkey_assert
  data       text NOT NULL,
  expires_at timestamptz NOT NULL
);
-- +goose Down
DROP TABLE account_challenges; DROP TABLE account_passkeys; DROP TABLE account_backup_codes;
DROP TABLE account_totp; DROP TABLE account_otps; DROP TABLE account_email;
