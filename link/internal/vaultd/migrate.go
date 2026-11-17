package vaultd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func readEnvJSON(path string) ([]EnvEntry, error) {
	b, err := secureReadFile(path, true)
	if err != nil {
		return nil, err
	}
	defer zero(b)
	var entries []EnvEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, errors.New("env.json is not valid")
	}
	return entries, nil
}

// removeEnvJSON overwrites env.json with zeros and unlinks it (and its empty parent dir).
func removeEnvJSON(path string) error {
	if err := secureShred(path, true); err != nil {
		return err
	}
	if fi, err := os.Lstat(filepath.Dir(path)); err == nil && fi.IsDir() {
		_ = os.Remove(filepath.Dir(path)) // only succeeds when empty
	}
	return nil
}

// MigrateEnvJSON imports the legacy env.json entries into the store, then overwrites and
// unlinks the file. A missing file is not an error (nothing to migrate). The file stays in
// place when the import fails, so nothing is lost.
func (d *Daemon) MigrateEnvJSON(path string) (int, error) {
	entries, err := readEnvJSON(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	d.S.mu.Lock()
	n := 0
	for _, e := range entries {
		if !validID(e.ID) {
			continue
		}
		if err := d.putLegacy(e); err != nil {
			d.S.mu.Unlock()
			return n, err
		}
		n++
	}
	d.S.mu.Unlock()
	return n, removeEnvJSON(path)
}

// MigrateEnvFile is the root-side migration used by `synus-vaultd migrate-env`: it reads the
// file (the daemon user usually cannot), hands the entries to the running daemon through the
// socket, and only then overwrites and unlinks the file.
func MigrateEnvFile(ctx context.Context, c *Client, path string) (int, error) {
	entries, err := readEnvJSON(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var res struct {
		Imported int `json:"imported"`
	}
	if len(entries) > 0 {
		if err := c.Do(ctx, "import_env", map[string]any{"entries": entries}, &res); err != nil {
			return 0, err
		}
	}
	return res.Imported, removeEnvJSON(path)
}
