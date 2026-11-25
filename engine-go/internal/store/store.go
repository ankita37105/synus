// Package store is the SQLite persistence boundary for synus-hub. It owns one
// platform-wide control.db plus a lazily-opened, per-user vault.db (WAL),
// and implements contracts.Store.
//
// Vector search uses the sqlite-vec (vec0) extension. Loading the extension is
// best-effort: if it cannot be loaded the store still works, and HybridSearch
// degrades gracefully to the FTS5 (BM25) half only.
package store

import (
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/synus/hub/internal/contracts"
)

//go:embed schema_control.sql
var schemaControl string

//go:embed schema_vault.sql
var schemaVault string

// driverName is a custom go-sqlite3 driver whose ConnectHook attempts to load
// the sqlite-vec extension. Registered exactly once per process.
const driverName = "sqlite3_synus_vec"

var registerOnce sync.Once

// vecLoadable reports whether the sqlite-vec extension was successfully loaded
// on at least one connection. It only ever flips from false to true and is used
// as a cheap hint; HybridSearch still guards the query itself.
var vecLoadable bool

func registerDriver() {
	registerOnce.Do(func() {
		sql.Register(driverName, &sqlite3.SQLiteDriver{
			ConnectHook: func(conn *sqlite3.SQLiteConn) error {
				for _, lib := range vecExtensionCandidates() {
					// Try the common entry points used by sqlite-vec builds.
					if err := conn.LoadExtension(lib, "sqlite3_vec_init"); err == nil {
						vecLoadable = true
						return nil
					}
					if err := conn.LoadExtension(lib, ""); err == nil {
						vecLoadable = true
						return nil
					}
				}
				// Not fatal: the connection is still usable without vectors.
				return nil
			},
		})
	})
}

// vecExtensionCandidates returns paths/names to try when loading sqlite-vec.
// SQLITE_VEC_PATH wins if set; otherwise we fall back to the platform's usual
// shared-library names resolved via the loader search path.
func vecExtensionCandidates() []string {
	var out []string
	if p := os.Getenv("SQLITE_VEC_PATH"); p != "" {
		out = append(out, p)
	}
	out = append(out, "vec0", "libsqlite_vec", "sqlite-vec", "vec")
	return out
}

// Store is the concrete contracts.Store implementation.
type Store struct {
	dataDir   string
	masterKey []byte // normalized to 32 bytes (see newCipher)

	control *sql.DB

	mu     sync.RWMutex
	vaults map[string]*vaultDB // userID -> open vault handle
}

// vaultDB is a per-user vault handle plus whether its sqlite-vec vector index
// was successfully created (if not, HybridSearch uses the FTS5 half only).
type vaultDB struct {
	db  *sql.DB // single writer connection
	ro  *sql.DB // read-only pool; WAL lets readers run beside the writer
	vec bool
}

var _ contracts.Store = (*Store)(nil)

// New opens <dataDir>/control.db (creating it and its schema if needed) and
// prepares the per-user vault cache. masterKey seals hub-owned secrets at rest.
func New(dataDir string, masterKey []byte) (contracts.Store, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("store: dataDir is required")
	}
	if len(masterKey) == 0 {
		return nil, fmt.Errorf("store: masterKey is required")
	}
	registerDriver()

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create dataDir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "vaults"), 0o700); err != nil {
		return nil, fmt.Errorf("store: create vaults dir: %w", err)
	}
	// MkdirAll leaves pre-existing dirs untouched; tighten them best-effort
	// (a mounted volume we do not own may refuse, which is fine).
	_ = os.Chmod(dataDir, 0o700)
	_ = os.Chmod(filepath.Join(dataDir, "vaults"), 0o700)

	control, err := openDB(filepath.Join(dataDir, "control.db"))
	if err != nil {
		return nil, fmt.Errorf("store: open control.db: %w", err)
	}
	if _, err := control.Exec(schemaControl); err != nil {
		control.Close()
		return nil, fmt.Errorf("store: apply control schema: %w", err)
	}
	if err := ensureColumn(control, "users", "name", "TEXT NOT NULL DEFAULT ''"); err != nil {
		control.Close()
		return nil, fmt.Errorf("store: migrate users: %w", err)
	}
	if err := migrateNodes(control); err != nil {
		control.Close()
		return nil, fmt.Errorf("store: migrate nodes: %w", err)
	}
	if err := migrateProjects(control); err != nil {
		control.Close()
		return nil, fmt.Errorf("store: migrate projects: %w", err)
	}
	if err := migrateBotColumns(control); err != nil {
		control.Close()
		return nil, fmt.Errorf("store: migrate bot columns: %w", err)
	}

	return &Store{
		dataDir:   dataDir,
		masterKey: normalizeKey(masterKey),
		control:   control,
		vaults:    make(map[string]*vaultDB),
	}, nil
}

// openDB opens a WAL-mode SQLite database with a sane busy timeout. A single
// writer connection avoids "database is locked" churn on a small VPS while WAL
// still permits concurrent readers.
func openDB(path string) (*sql.DB, error) {
	dsn := path + "?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=ON&_secure_delete=ON"
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// userIDPattern is the only accepted shape for a user id. User ids are joined
// into vault file paths, so anything outside this set (path separators, dots,
// drive letters, NUL, ...) is rejected before the filesystem is touched.
var userIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ErrInvalidUserID is returned when a userID does not match userIDPattern.
var ErrInvalidUserID = errors.New("store: invalid userID")

// validateUserID rejects empty or malformed user ids.
func validateUserID(userID string) error {
	if !userIDPattern.MatchString(userID) {
		return fmt.Errorf("%w: %q", ErrInvalidUserID, userID)
	}
	return nil
}

// openReadPool opens a pool of read-only connections to an existing WAL
// database, so readers never queue behind the single writer connection.
func openReadPool(path string) (*sql.DB, error) {
	db, err := sql.Open(driverName, path+"?_busy_timeout=5000&_foreign_keys=ON&_query_only=1")
	if err != nil {
		return nil, err
	}
	n := runtime.NumCPU() * 2
	if n < 4 {
		n = 4
	}
	if n > 16 {
		n = 16
	}
	db.SetMaxOpenConns(n)
	db.SetMaxIdleConns(n)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// close closes the read pool and the writer connection.
func (v *vaultDB) close() error {
	var first error
	if v.ro != nil {
		first = v.ro.Close()
	}
	if err := v.db.Close(); err != nil && first == nil {
		first = err
	}
	return first
}

// vault returns the cached, schema-applied vault handle for userID, opening it
// on first use.
func (s *Store) vault(userID string) (*vaultDB, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	s.mu.RLock()
	cached, ok := s.vaults[userID]
	s.mu.RUnlock()
	if ok {
		return cached, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.vaults[userID]; ok {
		return v, nil
	}
	path := filepath.Join(s.dataDir, "vaults", userID+".db")
	db, err := openDB(path)
	if err != nil {
		return nil, fmt.Errorf("store: open vault %s: %w", userID, err)
	}
	vecOK, err := applyVaultSchema(db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("store: apply vault schema %s: %w", userID, err)
	}
	if !vecOK {
		log.Printf("store: vault %s opened without sqlite-vec; vector search disabled (FTS5 only)", userID)
	}
	ro, err := openReadPool(path)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("store: open vault read pool %s: %w", userID, err)
	}
	v := &vaultDB{db: db, ro: ro, vec: vecOK}
	s.vaults[userID] = v
	return v, nil
}

// applyVaultSchema executes the vault schema statement by statement. Every
// statement is required except the sqlite-vec vec0 virtual table: if that one
// fails (extension not loadable) it is skipped and vecOK is reported false.
func applyVaultSchema(db *sql.DB) (vecOK bool, err error) {
	vecOK = true
	for _, stmt := range splitStatements(schemaVault) {
		isVec := strings.Contains(stmt, "vec0")
		if _, err := db.Exec(stmt); err != nil {
			if isVec {
				vecOK = false
				log.Printf("store: skipping vec0 index (sqlite-vec unavailable): %v", err)
				continue
			}
			return false, err
		}
	}
	for _, m := range [][3]string{
		{"threads", "node_id", "TEXT NOT NULL DEFAULT ''"},
		{"threads", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "task_id", "TEXT NOT NULL DEFAULT ''"},
		{"threads", "project_id", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "read_at", "INTEGER"},
		// Bots (Phase 1).
		{"threads", "bot_id", "TEXT NOT NULL DEFAULT ''"},
		{"threads", "kind", "TEXT NOT NULL DEFAULT ''"},
		{"threads", "summary", "TEXT NOT NULL DEFAULT ''"},
		{"threads", "session_epoch", "INTEGER NOT NULL DEFAULT 0"},
		{"threads", "last_preview", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "author_kind", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "author_bot_id", "TEXT NOT NULL DEFAULT ''"},
		// Phase 3 (bot messaging): timeline-line / bot message JSON.
		{"messages", "meta", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := ensureColumn(db, m[0], m[1], m[2]); err != nil {
			return false, err
		}
	}
	if err := vaultBotBackfill(db); err != nil {
		return false, fmt.Errorf("bots backfill: %w", err)
	}
	return vecOK, nil
}

// splitStatements breaks a SQL script into individual statements on semicolons,
// dropping blank fragments and standalone comment lines. The vault schema has
// no semicolons inside string literals, so a simple split is safe here.
func splitStatements(script string) []string {
	var out []string
	for _, raw := range strings.Split(script, ";") {
		var lines []string
		for _, ln := range strings.Split(raw, "\n") {
			t := strings.TrimSpace(ln)
			if t == "" || strings.HasPrefix(t, "--") {
				continue
			}
			lines = append(lines, ln)
		}
		if len(lines) == 0 {
			continue
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return out
}

// Close closes every open vault and the control database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var firstErr error
	for id, v := range s.vaults {
		if err := v.close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(s.vaults, id)
	}
	if err := s.control.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// --- small helpers ---

// newID returns a random 128-bit hex identifier.
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read never fails on supported platforms; fall back defensively.
		log.Printf("store: rand.Read: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// encodeVec serializes a float32 slice to the little-endian byte layout that
// sqlite-vec's vec0 MATCH operator accepts for a query/stored vector.
func encodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

// ensureColumn adds a column to a table created by an older schema version.
func ensureColumn(db *sql.DB, table, column, ddl string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		if n == column {
			found = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, ddl))
	return err
}
