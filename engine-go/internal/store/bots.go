package store

// bots.go implements contracts.BotStore for SQLite (Phase 1, "bots as the core
// object"). The bots and bot_folders tables live in control.db, next to
// agent_profiles and tasks: bots are per-user rows like every other control
// table, the default bot is created from agent_profiles (control.db) and tasks
// (control.db) reference bot ids, so keeping them together lets DefaultBot
// create-and-backfill tasks in one database. Threads and messages stay in the
// per-user vault.db and only carry the bot id as a plain column (no join is
// needed across files). Following the RESERVED rule the tables are created
// lazily here, never in schema_control.sql.
//
// Backfill (idempotent): the vault open path (applyVaultSchema) derives
// messages.author_kind from role and sets threads.kind='topic' where empty;
// DefaultBot, once per user per process, stamps the default bot id on the
// user's threads and tasks whose bot_id is ''. SaveAgentProfile keeps the
// default bot's name/avatar in sync (PUT /api/agent compatibility shim).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotStore = (*Store)(nil)

const schemaBots = `
CREATE TABLE IF NOT EXISTS bots(
  id                  TEXT PRIMARY KEY,
  user_id             TEXT NOT NULL,
  handle              TEXT NOT NULL,
  name                TEXT NOT NULL,
  label               TEXT NOT NULL DEFAULT '',
  instructions        TEXT NOT NULL DEFAULT '',
  avatar_shape        TEXT NOT NULL DEFAULT 'orb',
  avatar_color        INTEGER NOT NULL DEFAULT 1,
  avatar_legacy_color TEXT NOT NULL DEFAULT '',
  folder_id           TEXT NOT NULL DEFAULT '',
  pinned              INTEGER NOT NULL DEFAULT 0,
  hidden              INTEGER NOT NULL DEFAULT 0,
  sort                INTEGER NOT NULL DEFAULT 0,
  model               TEXT NOT NULL DEFAULT '',
  model_secret_id     TEXT NOT NULL DEFAULT '',
  pool_id             TEXT NOT NULL DEFAULT '',
  node_id             TEXT NOT NULL DEFAULT '',
  notify              INTEGER NOT NULL DEFAULT 1,
  is_default          INTEGER NOT NULL DEFAULT 0,
  dm_thread_id        TEXT NOT NULL DEFAULT '',
  memory_policy       TEXT NOT NULL DEFAULT 'shared+private',
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL,
  archived_at         INTEGER NOT NULL DEFAULT 0,
  project_id          TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bots_handle ON bots(user_id, handle);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bots_default ON bots(user_id) WHERE is_default = 1;
CREATE INDEX IF NOT EXISTS idx_bots_user ON bots(user_id, sort, created_at);

CREATE TABLE IF NOT EXISTS bot_folders(
  id        TEXT PRIMARY KEY,
  user_id   TEXT NOT NULL,
  name      TEXT NOT NULL,
  sort      INTEGER NOT NULL DEFAULT 0,
  collapsed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_bot_folders_user ON bot_folders(user_id, sort);
`

const botCols = `id, user_id, handle, name, label, instructions, avatar_shape, avatar_color, avatar_legacy_color,
	folder_id, pinned, hidden, sort, model, model_secret_id, pool_id, node_id, notify, is_default,
	dm_thread_id, memory_policy, created_at, updated_at, archived_at, project_id`

var (
	botsSchemaDone sync.Map // *Store -> struct{}
	botsSchemaMu   sync.Mutex
	// botsBackfilled records (store, user) pairs whose threads/tasks were
	// stamped with the default bot id in this process.
	botsBackfilled sync.Map // botsBackfillKey -> struct{}
	// defaultBotMu serializes default-bot creation (single control writer anyway).
	defaultBotMu sync.Mutex
)

type botsBackfillKey struct {
	s      *Store
	userID string
}

// migrateBotColumns adds the Phase 1 task columns to control.db. It runs at
// open time (not lazily) because every task query selects them.
func migrateBotColumns(db *sql.DB) error {
	for _, c := range [][3]string{
		{"tasks", "bot_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "origin", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "hop", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := ensureColumn(db, c[0], c[1], c[2]); err != nil {
			return err
		}
	}
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_tasks_bot ON tasks(user_id, bot_id)`)
	return err
}

// vaultBotBackfill derives the Phase 1 vault columns that need no bot id. Safe
// to run on every vault open.
func vaultBotBackfill(db *sql.DB) error {
	for _, q := range []string{
		`UPDATE threads SET kind = 'topic' WHERE kind = ''`,
		`UPDATE messages SET author_kind = CASE role WHEN 'user' THEN 'user' WHEN 'assistant' THEN 'bot' ELSE 'system' END
		 WHERE author_kind = ''`,
		`CREATE INDEX IF NOT EXISTS idx_threads_bot ON threads(bot_id)`,
	} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// bdb returns control.db with the bot tables guaranteed to exist.
func (s *Store) bdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := botsSchemaDone.Load(s); ok {
		return s.control, nil
	}
	botsSchemaMu.Lock()
	defer botsSchemaMu.Unlock()
	if _, ok := botsSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaBots); err != nil {
		return nil, fmt.Errorf("store: apply bots schema: %w", err)
	}
	// bots made before projects had no project_id column
	if err := ensureColumn(s.control, "bots", "project_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return nil, fmt.Errorf("store: bots project_id: %w", err)
	}
	botsSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

// --- avatar colours ---

// legacyPalette maps the old agent-profile hex colours to palette indexes.
var legacyPalette = map[string]int{
	"#2f7bff": 6, "#8b5cf6": 7, "#ec4899": 8, "#f97316": 1, "#eab308": 3,
	"#22c55e": 4, "#14b8a6": 5, "#a1a1a1": 10,
}

// paletteHex is the reverse map, used to answer GetAgentProfile for a bot whose
// colour was picked from the new palette (indexes 2 and 9 have no legacy hex).
var paletteHex = map[int]string{
	6: "#2f7bff", 7: "#8b5cf6", 8: "#ec4899", 1: "#f97316", 3: "#eab308",
	4: "#22c55e", 5: "#14b8a6", 10: "#a1a1a1",
}

// legacyColorIndex maps a legacy '#rrggbb' to a palette index (default 6).
func legacyColorIndex(hex string) int {
	if i, ok := legacyPalette[strings.ToLower(strings.TrimSpace(hex))]; ok {
		return i
	}
	return 6
}

func avatarHex(a contracts.BotAvatar) string {
	if a.LegacyColor != "" && legacyColorIndex(a.LegacyColor) == a.Color {
		return a.LegacyColor
	}
	if h, ok := paletteHex[a.Color]; ok {
		return h
	}
	if a.LegacyColor != "" {
		return a.LegacyColor
	}
	return "#2f7bff"
}

func clampColor(c int) int {
	if c < 1 || c > 10 {
		return 1
	}
	return c
}

// --- handles ---

const maxHandleLen = 32

// botHandle makes a handle slug: lowercase ASCII letters, digits, single hyphens.
func botHandle(name string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLower(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	h := strings.Trim(b.String(), "-")
	if len(h) > maxHandleLen {
		h = strings.Trim(h[:maxHandleLen], "-")
	}
	if h == "" {
		h = "synus"
	}
	return h
}

// uniqueHandle returns base, or base-2, base-3, ... not yet used by the user.
func uniqueHandle(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID, base string) (string, error) {
	for n := 1; n < 10000; n++ {
		h := base
		if n > 1 {
			h = base + "-" + strconv.Itoa(n)
		}
		var one int
		err := q.QueryRowContext(ctx, `SELECT 1 FROM bots WHERE user_id = ? AND handle = ?`, userID, h).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return h, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("store: no free handle for %q", base)
}

// --- scan ---

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func scanBot(r rowScanner) (contracts.Bot, error) {
	var (
		b                       contracts.Bot
		pinned, hidden, notify  int
		isDef                   int
		created, updated, archd int64
	)
	err := r.Scan(&b.ID, &b.UserID, &b.Handle, &b.Name, &b.Label, &b.Instructions,
		&b.Avatar.Shape, &b.Avatar.Color, &b.Avatar.LegacyColor,
		&b.FolderID, &pinned, &hidden, &b.Sort, &b.Model, &b.ModelSecret, &b.PoolID, &b.NodeID,
		&notify, &isDef, &b.DMThreadID, &b.MemoryPolicy, &created, &updated, &archd, &b.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Bot{}, ErrNotFound
	}
	if err != nil {
		return contracts.Bot{}, err
	}
	b.Pinned, b.Hidden, b.Notify, b.IsDefault = pinned != 0, hidden != 0, notify != 0, isDef != 0
	b.CreatedAt = time.Unix(created, 0).UTC()
	b.UpdatedAt = time.Unix(updated, 0).UTC()
	if archd > 0 {
		t := time.Unix(archd, 0).UTC()
		b.ArchivedAt = &t
	}
	return b, nil
}

func validMemoryPolicy(p string) bool {
	return p == contracts.MemorySharedPrivate || p == contracts.MemoryPrivate
}

// --- BotStore ---

// ListBots returns the user's bots ordered by sort then creation.
func (s *Store) ListBots(ctx context.Context, userID string, includeArchived bool) ([]contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + botCols + ` FROM bots WHERE user_id = ?`
	if !includeArchived {
		q += ` AND archived_at = 0`
	}
	q += ` ORDER BY sort ASC, created_at ASC, rowid ASC`
	rows, err := db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list bots: %w", err)
	}
	defer rows.Close()
	out := []contracts.Bot{}
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetBot returns one of the user's bots (archived included); ErrNotFound.
func (s *Store) GetBot(ctx context.Context, userID, botID string) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.Bot{}, err
	}
	return scanBot(db.QueryRowContext(ctx, `SELECT `+botCols+` FROM bots WHERE id = ? AND user_id = ?`, botID, userID))
}

// CreateBot inserts a bot, filling id, handle, timestamps and defaults. The
// user's first bot (no default yet) becomes the default.
func (s *Store) CreateBot(ctx context.Context, b contracts.Bot) (contracts.Bot, error) {
	if err := validateUserID(b.UserID); err != nil {
		return contracts.Bot{}, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.Bot{}, err
	}
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" || utf8.RuneCountInString(b.Name) > 40 {
		return contracts.Bot{}, fmt.Errorf("store: bot name must be 1..40 characters")
	}
	if b.MemoryPolicy == "" {
		b.MemoryPolicy = contracts.MemorySharedPrivate
	}
	if !validMemoryPolicy(b.MemoryPolicy) {
		return contracts.Bot{}, fmt.Errorf("store: invalid memory policy %q", b.MemoryPolicy)
	}
	if b.Avatar.Shape == "" {
		b.Avatar.Shape = "orb"
	}
	b.Avatar.Color = clampColor(b.Avatar.Color)
	if b.ID == "" {
		b.ID = newID()
	}
	now := time.Now().UTC().Truncate(time.Second)
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	b.CreatedAt = b.CreatedAt.Truncate(time.Second)
	b.UpdatedAt = b.CreatedAt
	b.ArchivedAt = nil

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Bot{}, err
	}
	defer tx.Rollback()
	base := strings.TrimSpace(b.Handle)
	if base == "" {
		base = b.Name
	}
	if b.Handle, err = uniqueHandle(ctx, tx, b.UserID, botHandle(base)); err != nil {
		return contracts.Bot{}, err
	}
	var hasDefault int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bots WHERE user_id = ? AND is_default = 1`, b.UserID).Scan(&hasDefault); err != nil {
		return contracts.Bot{}, err
	}
	b.IsDefault = hasDefault == 0
	if _, err := tx.ExecContext(ctx, `INSERT INTO bots(`+botCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.UserID, b.Handle, b.Name, b.Label, b.Instructions,
		b.Avatar.Shape, b.Avatar.Color, b.Avatar.LegacyColor,
		b.FolderID, b2i(b.Pinned), b2i(b.Hidden), b.Sort, b.Model, b.ModelSecret, b.PoolID, b.NodeID,
		b2i(b.Notify), b2i(b.IsDefault), b.DMThreadID, b.MemoryPolicy,
		b.CreatedAt.Unix(), b.UpdatedAt.Unix(), 0, b.ProjectID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.Bot{}, fmt.Errorf("store: create bot: %w", contracts.ErrConflict)
		}
		return contracts.Bot{}, fmt.Errorf("store: create bot: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return contracts.Bot{}, err
	}
	return b, nil
}

// UpdateBot applies the non-nil fields of p.
func (s *Store) UpdateBot(ctx context.Context, userID, botID string, p contracts.BotPatch) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.Bot{}, err
	}
	var sets []string
	var args []any
	add := func(col string, v any) {
		sets = append(sets, col+" = ?")
		args = append(args, v)
	}
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if n == "" || utf8.RuneCountInString(n) > 40 {
			return contracts.Bot{}, fmt.Errorf("store: bot name must be 1..40 characters")
		}
		add("name", n)
	}
	if p.Label != nil {
		add("label", *p.Label)
	}
	if p.Instructions != nil {
		add("instructions", *p.Instructions)
	}
	if p.Avatar != nil {
		shape := p.Avatar.Shape
		if shape == "" {
			shape = "orb"
		}
		add("avatar_shape", shape)
		add("avatar_color", clampColor(p.Avatar.Color))
		add("avatar_legacy_color", p.Avatar.LegacyColor)
	}
	if p.FolderID != nil {
		add("folder_id", *p.FolderID)
	}
	if p.ProjectID != nil {
		add("project_id", *p.ProjectID)
	}
	if p.Pinned != nil {
		add("pinned", b2i(*p.Pinned))
	}
	if p.Hidden != nil {
		add("hidden", b2i(*p.Hidden))
	}
	if p.Sort != nil {
		add("sort", *p.Sort)
	}
	if p.Model != nil {
		add("model", *p.Model)
	}
	if p.ModelSecret != nil {
		add("model_secret_id", *p.ModelSecret)
	}
	if p.PoolID != nil {
		add("pool_id", *p.PoolID)
	}
	if p.NodeID != nil {
		add("node_id", *p.NodeID)
	}
	if p.Notify != nil {
		add("notify", b2i(*p.Notify))
	}
	if p.MemoryPolicy != nil {
		if !validMemoryPolicy(*p.MemoryPolicy) {
			return contracts.Bot{}, fmt.Errorf("store: invalid memory policy %q", *p.MemoryPolicy)
		}
		add("memory_policy", *p.MemoryPolicy)
	}
	if p.DMThreadID != nil {
		add("dm_thread_id", *p.DMThreadID)
	}
	now := time.Now().UTC().Unix()
	if p.Archived != nil {
		if *p.Archived {
			// Keep the first archive time when archiving twice.
			sets = append(sets, "archived_at = CASE WHEN archived_at = 0 THEN ? ELSE archived_at END")
			args = append(args, now)
		} else {
			add("archived_at", 0)
		}
	}
	if len(sets) == 0 {
		return s.GetBot(ctx, userID, botID)
	}
	add("updated_at", now)
	args = append(args, botID, userID)
	res, err := db.ExecContext(ctx, `UPDATE bots SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	if err != nil {
		return contracts.Bot{}, fmt.Errorf("store: update bot: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Bot{}, ErrNotFound
	}
	return s.GetBot(ctx, userID, botID)
}

// DefaultBot returns the user's default bot, creating it from the legacy agent
// profile (or "Synus", orb, colour 1) when the user has none, and backfills the
// user's threads and tasks with its id once per process. Idempotent.
func (s *Store) DefaultBot(ctx context.Context, userID string) (contracts.Bot, error) {
	b, err := s.ensureDefaultBot(ctx, userID)
	if err != nil {
		return contracts.Bot{}, err
	}
	key := botsBackfillKey{s, userID}
	if _, ok := botsBackfilled.Load(key); !ok {
		if err := s.backfillBotIDs(ctx, userID, b.ID); err != nil {
			// Not fatal: "" already means the default bot; retried next call.
			log.Printf("store: backfill bot ids for %s: %v", userID, err)
		} else {
			botsBackfilled.Store(key, struct{}{})
		}
	}
	return b, nil
}

func (s *Store) ensureDefaultBot(ctx context.Context, userID string) (contracts.Bot, error) {
	return s.ensureDefaultBotLocked(ctx, userID, false)
}

// ensureDefaultBotLocked is ensureDefaultBot; held means the caller already
// holds defaultBotMu (sync.Mutex is not reentrant).
func (s *Store) ensureDefaultBotLocked(ctx context.Context, userID string, held bool) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.Bot{}, err
	}
	get := func() (contracts.Bot, error) {
		return scanBot(db.QueryRowContext(ctx,
			`SELECT `+botCols+` FROM bots WHERE user_id = ? AND is_default = 1`, userID))
	}
	b, err := get()
	if !errors.Is(err, ErrNotFound) {
		return b, err
	}
	if !held {
		defaultBotMu.Lock()
		defer defaultBotMu.Unlock()
	}
	if b, err := get(); !errors.Is(err, ErrNotFound) {
		return b, err
	}
	nb := contracts.Bot{UserID: userID, Name: "Synus", Avatar: contracts.BotAvatar{Shape: "orb", Color: 1}, Notify: true}
	var name, shape, color string
	err = db.QueryRowContext(ctx, `SELECT name, shape, color FROM agent_profiles WHERE user_id = ?`, userID).Scan(&name, &shape, &color)
	switch {
	case err == nil:
		if n := strings.TrimSpace(name); n != "" {
			if utf8.RuneCountInString(n) > 40 {
				n = string([]rune(n)[:40])
			}
			nb.Name = n
		}
		if shape != "" {
			nb.Avatar.Shape = shape
		}
		nb.Avatar.Color = legacyColorIndex(color)
		nb.Avatar.LegacyColor = color
	case errors.Is(err, sql.ErrNoRows):
	default:
		return contracts.Bot{}, err
	}
	created, err := s.CreateBot(ctx, nb)
	if errors.Is(err, contracts.ErrConflict) {
		return get() // created concurrently by another writer
	}
	if err != nil {
		return contracts.Bot{}, err
	}
	return created, nil // CreateBot made it the default (none existed)
}

// backfillBotIDs stamps botID on the user's threads (vault.db) and tasks
// (control.db) that predate bots. Repeatable: it only touches bot_id = ''.
func (s *Store) backfillBotIDs(ctx context.Context, userID, botID string) error {
	if _, err := s.control.ExecContext(ctx,
		`UPDATE tasks SET bot_id = ? WHERE user_id = ? AND bot_id = ''`, botID, userID); err != nil {
		return fmt.Errorf("tasks: %w", err)
	}
	v, err := s.vault(userID)
	if err != nil {
		return err
	}
	if _, err := v.db.ExecContext(ctx, `UPDATE threads SET bot_id = ? WHERE bot_id = ''`, botID); err != nil {
		return fmt.Errorf("threads: %w", err)
	}
	return vaultBotBackfill(v.db)
}

var _ contracts.DefaultBotSwitcher = (*Store)(nil)

// SetDefaultBot makes botID the user's default bot and returns it together with
// the previous default (the same bot when it already was the default).
// Threads and tasks that still have an empty bot_id (they belong to the old
// default) are stamped with the old default's id first, so they do not move.
// The flag swap is one control.db transaction (clear the old, set the new) so
// idx_bots_default stays valid. Threads live in the user's vault.db, so the
// backfill is a separate, repeatable step. The lookups, the backfill and the
// swap all run under defaultBotMu, so the default cannot change between them;
// a crash between backfill and swap leaves the old default.
func (s *Store) SetDefaultBot(ctx context.Context, userID, botID string) (contracts.Bot, contracts.Bot, error) {
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	defaultBotMu.Lock()
	defer defaultBotMu.Unlock()
	cur, err := s.GetBot(ctx, userID, botID)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	if cur.IsDefault {
		return cur, cur, nil
	}
	if cur.ArchivedAt != nil {
		return contracts.Bot{}, contracts.Bot{}, fmt.Errorf("store: set default bot: archived: %w", contracts.ErrConflict)
	}
	old, err := s.ensureDefaultBotLocked(ctx, userID, true)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	if err := s.backfillBotIDs(ctx, userID, old.ID); err != nil {
		return contracts.Bot{}, contracts.Bot{}, fmt.Errorf("store: set default bot: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Unix()
	if _, err := tx.ExecContext(ctx,
		`UPDATE bots SET is_default = 0, updated_at = ? WHERE user_id = ? AND is_default = 1`, now, userID); err != nil {
		return contracts.Bot{}, contracts.Bot{}, fmt.Errorf("store: set default bot: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE bots SET is_default = 1, project_id = '', updated_at = ? WHERE id = ? AND user_id = ? AND archived_at = 0`, now, botID, userID)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, fmt.Errorf("store: set default bot: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Bot{}, contracts.Bot{}, fmt.Errorf("store: set default bot: archived: %w", contracts.ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	// New default: later backfills stamp its id; the profile view follows it
	// (defaultBotProfile reads the default bot row).
	botsBackfilled.Delete(botsBackfillKey{s, userID})
	nb, err := s.GetBot(ctx, userID, botID)
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	prev, err := s.GetBot(ctx, userID, old.ID)
	if err != nil {
		prev = old
	}
	return nb, prev, nil
}

// syncDefaultBotFromProfile mirrors a saved legacy agent profile onto the
// default bot (creating it from the profile when missing).
func (s *Store) syncDefaultBotFromProfile(ctx context.Context, userID string, p contracts.AgentProfile) error {
	b, err := s.DefaultBot(ctx, userID)
	if err != nil {
		return err
	}
	patch := contracts.BotPatch{}
	if n := strings.TrimSpace(p.Name); n != "" && utf8.RuneCountInString(n) <= 40 {
		patch.Name = &n
	}
	av := contracts.BotAvatar{Shape: p.Shape, Color: legacyColorIndex(p.Color), LegacyColor: p.Color}
	if av.Shape == "" {
		av.Shape = b.Avatar.Shape
	}
	patch.Avatar = &av
	_, err = s.UpdateBot(ctx, userID, b.ID, patch)
	return err
}

// defaultBotProfile returns the default bot as a legacy agent profile, if any.
func (s *Store) defaultBotProfile(ctx context.Context, userID string) (contracts.AgentProfile, bool, error) {
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.AgentProfile{}, false, err
	}
	b, err := scanBot(db.QueryRowContext(ctx,
		`SELECT `+botCols+` FROM bots WHERE user_id = ? AND is_default = 1`, userID))
	if errors.Is(err, ErrNotFound) {
		return contracts.AgentProfile{}, false, nil
	}
	if err != nil {
		return contracts.AgentProfile{}, false, err
	}
	// Exists mirrors "the user named their agent": a saved profile row, or a
	// default bot edited after it was created. An auto-created "Synus" bot alone
	// must not mark onboarding's name step done.
	var one int
	named := s.control.QueryRowContext(ctx, `SELECT 1 FROM agent_profiles WHERE user_id = ?`, userID).Scan(&one) == nil
	exists := named || b.UpdatedAt.After(b.CreatedAt)
	return contracts.AgentProfile{Name: b.Name, Shape: b.Avatar.Shape, Color: avatarHex(b.Avatar), Exists: exists}, true, nil
}

// --- folders ---

// ListBotFolders returns the user's folders ordered by sort.
func (s *Store) ListBotFolders(ctx context.Context, userID string) ([]contracts.BotFolder, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, user_id, name, sort, collapsed FROM bot_folders WHERE user_id = ? ORDER BY sort ASC, rowid ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list bot folders: %w", err)
	}
	defer rows.Close()
	out := []contracts.BotFolder{}
	for rows.Next() {
		var (
			f   contracts.BotFolder
			col int
		)
		if err := rows.Scan(&f.ID, &f.UserID, &f.Name, &f.Sort, &col); err != nil {
			return nil, err
		}
		f.Collapsed = col != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

// SaveBotFolder creates (ID == "") or updates a folder; ErrNotFound when the id
// does not belong to the user.
func (s *Store) SaveBotFolder(ctx context.Context, f contracts.BotFolder) (contracts.BotFolder, error) {
	if err := validateUserID(f.UserID); err != nil {
		return contracts.BotFolder{}, err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return contracts.BotFolder{}, err
	}
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		return contracts.BotFolder{}, fmt.Errorf("store: folder name is required")
	}
	if f.ID == "" {
		f.ID = newID()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO bot_folders(id, user_id, name, sort, collapsed) VALUES(?,?,?,?,?)`,
			f.ID, f.UserID, f.Name, f.Sort, b2i(f.Collapsed)); err != nil {
			return contracts.BotFolder{}, fmt.Errorf("store: create bot folder: %w", err)
		}
		return f, nil
	}
	res, err := db.ExecContext(ctx,
		`UPDATE bot_folders SET name = ?, sort = ?, collapsed = ? WHERE id = ? AND user_id = ?`,
		f.Name, f.Sort, b2i(f.Collapsed), f.ID, f.UserID)
	if err != nil {
		return contracts.BotFolder{}, fmt.Errorf("store: update bot folder: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.BotFolder{}, ErrNotFound
	}
	return f, nil
}

// DeleteBotFolder removes a folder; its bots move to Unassigned ('').
func (s *Store) DeleteBotFolder(ctx context.Context, userID, folderID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	db, err := s.bdb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM bot_folders WHERE id = ? AND user_id = ?`, folderID, userID)
	if err != nil {
		return fmt.Errorf("store: delete bot folder: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE bots SET folder_id = '', updated_at = ? WHERE user_id = ? AND folder_id = ?`,
		time.Now().UTC().Unix(), userID, folderID); err != nil {
		return fmt.Errorf("store: unassign bots: %w", err)
	}
	return tx.Commit()
}
