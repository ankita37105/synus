-- Private Vault "hub" key wrap: the user vault key sealed under a key derived from
-- SYNUS_MASTER_KEY, so every signed-in browser opens the vault (owner decision, see
-- docs/specs/PVAULT-API.md "Hub wrap"). Only widens the pv_keywraps.kind CHECK.
-- +goose Up
ALTER TABLE pv_keywraps DROP CONSTRAINT IF EXISTS pv_keywraps_kind_check;
ALTER TABLE pv_keywraps ADD CONSTRAINT pv_keywraps_kind_check
  CHECK (kind IN ('passphrase','passkey','recovery','node','hub'));
-- +goose Down
DELETE FROM pv_keywraps WHERE kind = 'hub';
ALTER TABLE pv_keywraps DROP CONSTRAINT IF EXISTS pv_keywraps_kind_check;
ALTER TABLE pv_keywraps ADD CONSTRAINT pv_keywraps_kind_check
  CHECK (kind IN ('passphrase','passkey','recovery','node'));
