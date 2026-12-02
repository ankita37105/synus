-- +goose Up
-- Team sharing for bot templates: an allow-list keyed by normalized email (pending
-- until an account has that VERIFIED email in account_email), so sharing cannot be
-- used to probe which accounts exist. SQLite creates it lazily in store/templates.go.

CREATE TABLE template_shares (
  template_id text        NOT NULL REFERENCES templates(id) ON DELETE CASCADE,
  email       text        NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  ord         bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (template_id, email)
);
CREATE INDEX template_shares_email_idx ON template_shares (email);

-- +goose Down
DROP TABLE template_shares;
