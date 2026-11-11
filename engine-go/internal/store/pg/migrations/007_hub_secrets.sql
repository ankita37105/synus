-- +goose Up
-- Hub-stored model keys: envelope-encrypted (AES-256-GCM) by the hub; never plaintext.
CREATE TABLE secret_blobs (
  secret_id  text        PRIMARY KEY,
  user_id    text        NOT NULL,
  blob       bytea       NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (secret_id, user_id) REFERENCES secrets(id, user_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE secret_blobs;
