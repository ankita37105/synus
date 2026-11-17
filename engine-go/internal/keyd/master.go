package keyd

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MinSecretBytes mirrors the hub's minimum for SYNUS_MASTER_KEY.
const MinSecretBytes = 32

// MasterEnv is what keyd reads from its (child) environment.
type MasterEnv struct {
	// Shared is true when the database may be used by several hub replicas
	// (Postgres): every replica must derive the same KEK, so the per-instance
	// key file is not mixed in and not used.
	Shared      bool
	MasterKey   string // SYNUS_MASTER_KEY (optional)
	TokenSecret string // SYNUS_TOKEN_SECRET (optional; only for M1)
}

// Master is the resolved key material (KEYD.md section 2).
type Master struct {
	// IKM is the input keying material of the v2 KEK ("M2", see ResolveMaster).
	IKM []byte
	// M1 is the legacy master used only to OPEN v1 blobs (nil when neither
	// SYNUS_MASTER_KEY nor a valid SYNUS_TOKEN_SECRET is available).
	M1 []byte
	// Mode: "env+file", "env", "file" or "derived" (see ResolveMaster).
	Mode string
}

// Clear zeroes the key material.
func (m *Master) Clear() {
	clear(m.IKM)
	clear(m.M1)
}

// DecodeSecret turns a configured secret into raw bytes exactly like the hub
// does for SYNUS_MASTER_KEY: std/raw base64, else the string verbatim.
func DecodeSecret(configured string) []byte {
	if raw, err := base64.StdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	if raw, err := base64.RawStdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	return []byte(configured)
}

// LegacyMaster is M1: what the hub used for blob crypto before keyd.
func LegacyMaster(env MasterEnv) ([]byte, error) {
	mk := strings.TrimSpace(env.MasterKey)
	if mk != "" {
		raw := DecodeSecret(mk)
		if len(raw) < MinSecretBytes {
			return nil, fmt.Errorf("keyd: SYNUS_MASTER_KEY must decode to at least %d bytes (got %d)", MinSecretBytes, len(raw))
		}
		return raw, nil
	}
	ts := strings.TrimSpace(env.TokenSecret)
	if ts == "" {
		return nil, nil
	}
	raw := DecodeSecret(ts)
	if len(raw) < MinSecretBytes {
		return nil, nil
	}
	h := hmac.New(sha256.New, raw)
	h.Write([]byte("synus-hub/master-key/v1"))
	return h.Sum(nil), nil
}

// ResolveMaster resolves the key material. dataDir/keyd/master.key is created
// on first start (32 random bytes, O_EXCL, 0600).
//
//   - SYNUS_MASTER_KEY set and the file usable: IKM = env || file ("env+file").
//     DEVIATION from KEYD.md (which says M2 = env): mixing in the keyd-owned
//     file means a hub process that still holds the env var in memory, or an
//     operator who can read the deploy environment, cannot derive any v2 KEK
//     without keyd's file. If the file cannot be created or read, IKM = env.
//   - SYNUS_MASTER_KEY unset: IKM = file ("file").
//   - unset and the file cannot be created: IKM = M1 ("derived": legacy
//     strength, reported loudly) so a read-only /data never breaks a deploy.
func ResolveMaster(dataDir string, env MasterEnv) (Master, error) {
	if env.Shared && strings.TrimSpace(env.MasterKey) == "" {
		// Without a per-instance file, the only other source is a key derived
		// from SYNUS_TOKEN_SECRET, which the (less trusted) hub process holds:
		// that would hand the hub the KEK. Refuse instead.
		return Master{}, errors.New("keyd: shared database (Valkey/replicas) requires SYNUS_MASTER_KEY; refusing to derive the key from SYNUS_TOKEN_SECRET, which the hub process also holds")
	}
	m1, err := LegacyMaster(env)
	if err != nil {
		return Master{}, err
	}
	var envKey []byte
	if mk := strings.TrimSpace(env.MasterKey); mk != "" {
		envKey = DecodeSecret(mk)
	}
	var file []byte
	ferr := errors.New("shared database: no per-instance key file")
	if !env.Shared {
		file, ferr = loadOrCreateKeyFile(filepath.Join(dataDir, "keyd"))
	}
	var unusable *KeyFileError
	if errors.As(ferr, &unusable) {
		// The key file exists but cannot be used: never fall back silently to
		// another key, that would make every v2 blob unreadable.
		return Master{}, ferr
	}
	switch {
	case envKey != nil && ferr == nil:
		ikm := append(append([]byte{}, envKey...), file...)
		clear(file)
		return Master{IKM: ikm, M1: m1, Mode: "env+file"}, nil
	case envKey != nil:
		return Master{IKM: append([]byte{}, envKey...), M1: m1, Mode: "env"}, nil
	case ferr == nil:
		return Master{IKM: file, M1: m1, Mode: "file"}, nil
	case m1 != nil:
		return Master{IKM: append([]byte{}, m1...), M1: m1, Mode: "derived"}, nil
	}
	return Master{}, fmt.Errorf("keyd: no key material: set SYNUS_MASTER_KEY or SYNUS_TOKEN_SECRET, or make %s writable (%v)", filepath.Join(dataDir, "keyd"), ferr)
}

// KeyFileError means master.key exists but is unreadable or malformed.
type KeyFileError struct{ Err error }

func (e *KeyFileError) Error() string {
	return "keyd: master.key exists but cannot be used: " + e.Err.Error()
}
func (e *KeyFileError) Unwrap() error { return e.Err }

func loadOrCreateKeyFile(dir string) ([]byte, error) {
	if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, &KeyFileError{Err: fmt.Errorf("%s is a symlink", dir)}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "master.key")
	for i := 0; i < 3; i++ {
		if fi, lerr := os.Lstat(p); lerr == nil && !fi.Mode().IsRegular() {
			return nil, &KeyFileError{Err: fmt.Errorf("not a regular file (%v)", fi.Mode().Type())}
		}
		if b, err := readKeyFileSafe(p); err == nil {
			if len(b) < 32 {
				return nil, &KeyFileError{Err: errors.New("shorter than 32 bytes")}
			}
			return b, nil
		} else if !os.IsNotExist(err) {
			var kfe *KeyFileError
			if errors.As(err, &kfe) {
				return nil, err
			}
			if _, serr := os.Lstat(p); serr == nil {
				return nil, &KeyFileError{Err: err}
			}
			return nil, err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollow, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue // lost a race with a concurrent start: read theirs
			}
			return nil, err
		}
		k := randBytes(32)
		_, werr := f.Write(k)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(p)
			clear(k)
			return nil, errors.Join(werr, cerr)
		}
		return k, nil
	}
	return nil, errors.New("keyd: could not create master.key")
}
