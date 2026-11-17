-- +goose Up
-- synus-keyd lease registry (docs/specs/KEYD.md section 4.4): shared lease
-- METADATA so every hub replica agrees on whether a private connector is
-- unlocked, when that ends, and when it was dropped. No key material is ever
-- stored here; the key stays in the RAM of the replica that took lease.put.
CREATE TABLE keyd_leases (
  user_id      text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  connector_id text        NOT NULL,
  expires_at   timestamptz NOT NULL,
  source       text        NOT NULL DEFAULT '',
  updated_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, connector_id)
);
CREATE INDEX keyd_leases_exp_idx ON keyd_leases (expires_at);

-- +goose Down
DROP TABLE keyd_leases;
