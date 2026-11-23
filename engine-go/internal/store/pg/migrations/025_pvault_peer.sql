-- Private Vault peer delivery (docs/specs/PVAULT-NODE.md, frame pv.peer): a login one server saved,
-- sealed to another server's vault key, waiting for that server to come online. The hub only holds
-- ciphertext it cannot open. Rows are deleted when the target acks, after 30 days, or capped at 500 per target.
-- +goose Up
CREATE TABLE pv_peer (
  user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_node    text NOT NULL,
  id         text NOT NULL,
  from_node  text NOT NULL,
  sealed     text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, to_node, id),
  FOREIGN KEY (to_node, user_id) REFERENCES nodes(id, user_id) ON DELETE CASCADE
);
-- +goose Down
DROP TABLE IF EXISTS pv_peer;
