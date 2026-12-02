package pg

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.BotStore = (*Store)(nil)

const botCols = `id, user_id, handle, name, label, instructions, avatar_shape, avatar_color, avatar_legacy_color,
	folder_id, pinned, hidden, sort, model, model_secret_id, pool_id, node_id, notify, is_default,
	dm_thread_id, memory_policy, created_at, updated_at, archived_at, project_id`

const botFolderCols = `id, user_id, name, sort, collapsed`

func scanBot(r pgx.Row) (contracts.Bot, error) {
	var (
		b       contracts.Bot
		cr, upd time.Time
		arch    *time.Time
	)
	if err := r.Scan(&b.ID, &b.UserID, &b.Handle, &b.Name, &b.Label, &b.Instructions,
		&b.Avatar.Shape, &b.Avatar.Color, &b.Avatar.LegacyColor,
		&b.FolderID, &b.Pinned, &b.Hidden, &b.Sort, &b.Model, &b.ModelSecret, &b.PoolID, &b.NodeID,
		&b.Notify, &b.IsDefault, &b.DMThreadID, &b.MemoryPolicy, &cr, &upd, &arch, &b.ProjectID); err != nil {
		return contracts.Bot{}, mapErr("scan bot", err)
	}
	b.CreatedAt, b.UpdatedAt = cr.UTC(), upd.UTC()
	if arch != nil {
		a := arch.UTC()
		b.ArchivedAt = &a
	}
	return b, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slugHandle is the handle derived from a bot name: lowercase, runs of
// non-alphanumerics become '-', trimmed, "synus" when empty. Migration 027
// computes the same slug in SQL for the backfilled default bots.
func slugHandle(name string) string {
	h := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
	if len(h) > 40 {
		h = strings.TrimRight(h[:40], "-")
	}
	if h == "" {
		return "synus"
	}
	return h
}

// Legacy agent-profile colours and the palette index (1..10) they map to.
var legacyColorIndex = map[string]int{
	"#2f7bff": 6, "#8b5cf6": 7, "#ec4899": 8, "#f97316": 1,
	"#eab308": 3, "#22c55e": 4, "#14b8a6": 5, "#a1a1a1": 10,
}

// paletteLegacyHex is the hex the old /api/agent view reports for a palette
// index without a stored legacy colour (closest legacy colour, else the token).
var paletteLegacyHex = [11]string{"", "#f97316", "#e8706a", "#eab308", "#22c55e", "#14b8a6",
	"#2f7bff", "#8b5cf6", "#ec4899", "#c9a27e", "#a1a1a1"}

func legacyToIndex(hex string) int {
	if i, ok := legacyColorIndex[strings.ToLower(strings.TrimSpace(hex))]; ok {
		return i
	}
	return 6
}

func clampAvatar(a contracts.BotAvatar) contracts.BotAvatar {
	if a.Shape == "" {
		a.Shape = "orb"
	}
	if a.Color < 1 || a.Color > 10 {
		a.Color = 1
	}
	return a
}

// profileColor is the #rrggbb shown to old clients for a bot avatar.
func profileColor(a contracts.BotAvatar) string {
	if a.LegacyColor != "" {
		return a.LegacyColor
	}
	if a.Color >= 1 && a.Color <= 10 {
		return paletteLegacyHex[a.Color]
	}
	return paletteLegacyHex[1]
}

// lockUserBots serialises bot creation of one user (handle dedupe and the
// first-bot-is-default rule) inside tx; released on commit or rollback.
func lockUserBots(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "synus-bots:"+userID)
	return err
}

// ListBots returns the user's bots ordered by sort, then creation.
func (s *Store) ListBots(ctx context.Context, userID string, includeArchived bool) ([]contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	q := `SELECT ` + botCols + ` FROM bots WHERE user_id = $1`
	if !includeArchived {
		q += ` AND archived_at IS NULL`
	}
	q += ` ORDER BY sort ASC, created_at ASC, ord ASC`
	rows, err := s.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, mapErr("list bots", err)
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
	return out, mapErr("list bots", rows.Err())
}

// GetBot returns one bot of the user (archived included); ErrNotFound if absent.
func (s *Store) GetBot(ctx context.Context, userID, botID string) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	return scanBot(s.pool.QueryRow(ctx,
		`SELECT `+botCols+` FROM bots WHERE user_id = $1 AND id = $2`, userID, botID))
}

// CreateBot inserts a bot. ID, Handle (deduped with -2, -3 ... suffixes),
// timestamps and defaults are filled in; the user's first bot becomes default.
func (s *Store) CreateBot(ctx context.Context, b contracts.Bot) (contracts.Bot, error) {
	return s.createBot(ctx, b, false)
}

func (s *Store) createBot(ctx context.Context, b contracts.Bot, forceDefault bool) (contracts.Bot, error) {
	if err := validateUserID(b.UserID); err != nil {
		return contracts.Bot{}, err
	}
	if b.ID == "" {
		b.ID = newID()
	}
	b.Avatar = clampAvatar(b.Avatar)
	if b.MemoryPolicy == "" {
		b.MemoryPolicy = contracts.MemorySharedPrivate
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	b.CreatedAt = b.CreatedAt.UTC().Truncate(time.Second)
	b.UpdatedAt = b.CreatedAt
	b.ArchivedAt = nil
	base := slugHandle(b.Handle)
	if strings.TrimSpace(b.Handle) == "" {
		base = slugHandle(b.Name)
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockUserBots(ctx, tx, b.UserID); err != nil {
			return err
		}
		var hasDefault bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM bots WHERE user_id = $1 AND is_default)`, b.UserID).Scan(&hasDefault); err != nil {
			return err
		}
		if forceDefault && hasDefault {
			return fmt.Errorf("%w: user already has a default bot", contracts.ErrConflict)
		}
		b.IsDefault = !hasDefault
		// Collect taken handles with this base in one query, then pick the first free one.
		rows, err := tx.Query(ctx,
			`SELECT handle FROM bots WHERE user_id = $1 AND (handle = $2 OR handle LIKE $3)`,
			b.UserID, base, likeLiteral(base)+"-%")
		if err != nil {
			return err
		}
		taken := map[string]bool{}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return err
			}
			taken[h] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		b.Handle = base
		for n := 2; taken[b.Handle]; n++ {
			b.Handle = base + "-" + strconv.Itoa(n)
		}
		_, err = tx.Exec(ctx, `INSERT INTO bots(`+botCols+`)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)`,
			b.ID, b.UserID, b.Handle, b.Name, b.Label, b.Instructions,
			b.Avatar.Shape, b.Avatar.Color, b.Avatar.LegacyColor,
			b.FolderID, b.Pinned, b.Hidden, b.Sort, b.Model, b.ModelSecret, b.PoolID, b.NodeID,
			b.Notify, b.IsDefault, b.DMThreadID, b.MemoryPolicy, b.CreatedAt, b.UpdatedAt, nil, b.ProjectID)
		return err
	})
	if err != nil {
		return contracts.Bot{}, mapErr("create bot", err)
	}
	return b, nil
}

// likeLiteral escapes LIKE metacharacters (handles are slugs, but be safe).
func likeLiteral(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// UpdateBot applies a patch. The handle never changes on rename. Changes to
// the default bot's name/avatar are mirrored into agent_profiles so the old
// GET /api/agent view stays in sync.
func (s *Store) UpdateBot(ctx context.Context, userID, botID string, p contracts.BotPatch) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	var out contracts.Bot
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanBot(tx.QueryRow(ctx,
			`SELECT `+botCols+` FROM bots WHERE user_id = $1 AND id = $2 FOR UPDATE`, userID, botID))
		if err != nil {
			return err
		}
		var sl setList
		str := func(col string, v *string) {
			if v != nil {
				sl.add(col, *v)
			}
		}
		boolean := func(col string, v *bool) {
			if v != nil {
				sl.add(col, *v)
			}
		}
		str("name", p.Name)
		str("label", p.Label)
		str("instructions", p.Instructions)
		if p.Avatar != nil {
			a := clampAvatar(*p.Avatar)
			sl.add("avatar_shape", a.Shape)
			sl.add("avatar_color", a.Color)
			sl.add("avatar_legacy_color", a.LegacyColor)
		}
		str("folder_id", p.FolderID)
		str("project_id", p.ProjectID)
		boolean("pinned", p.Pinned)
		boolean("hidden", p.Hidden)
		if p.Sort != nil {
			sl.add("sort", *p.Sort)
		}
		str("model", p.Model)
		str("model_secret_id", p.ModelSecret)
		str("pool_id", p.PoolID)
		str("node_id", p.NodeID)
		boolean("notify", p.Notify)
		if p.MemoryPolicy != nil {
			mp := *p.MemoryPolicy
			if mp == "" {
				mp = contracts.MemorySharedPrivate
			}
			sl.add("memory_policy", mp)
		}
		str("dm_thread_id", p.DMThreadID)
		if p.Archived != nil {
			switch {
			case *p.Archived && cur.ArchivedAt == nil:
				sl.add("archived_at", nowSec())
			case !*p.Archived && cur.ArchivedAt != nil:
				sl.add("archived_at", nil)
			}
		}
		if sl.empty() {
			out = cur
			return nil
		}
		sl.add("updated_at", nowSec())
		q, args := sl.update("bots", []string{"user_id", "id"}, []any{userID, botID}, botCols)
		if out, err = scanBot(tx.QueryRow(ctx, q, args...)); err != nil {
			return err
		}
		if out.IsDefault && (p.Name != nil || p.Avatar != nil) {
			_, err = tx.Exec(ctx,
				`INSERT INTO agent_profiles(user_id, name, shape, color, updated_at) VALUES($1,$2,$3,$4,$5)
				 ON CONFLICT (user_id) DO UPDATE SET
				   name = EXCLUDED.name, shape = EXCLUDED.shape, color = EXCLUDED.color, updated_at = EXCLUDED.updated_at`,
				userID, out.Name, out.Avatar.Shape, profileColor(out.Avatar), nowSec())
		}
		return err
	})
	if err != nil {
		return contracts.Bot{}, mapErr("update bot", err)
	}
	return out, nil
}

// DefaultBot returns the user's default bot, creating it from the legacy agent
// profile (or "Synus", orb, colour 1) when the user has none. Idempotent and
// safe under concurrent callers.
func (s *Store) DefaultBot(ctx context.Context, userID string) (contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, err
	}
	get := func() (contracts.Bot, error) {
		return scanBot(s.pool.QueryRow(ctx,
			`SELECT `+botCols+` FROM bots WHERE user_id = $1 AND is_default`, userID))
	}
	b, err := get()
	if !errors.Is(err, contracts.ErrNotFound) {
		return b, err
	}
	nb := contracts.Bot{UserID: userID, Name: "Synus", Avatar: contracts.BotAvatar{Shape: "orb", Color: 1}}
	prof, err := s.GetAgentProfile(ctx, userID)
	if err != nil {
		return contracts.Bot{}, err
	}
	if prof.Exists {
		if n := strings.TrimSpace(prof.Name); n != "" {
			if len(n) > 40 {
				n = strings.TrimSpace(n[:40])
			}
			nb.Name = n
		}
		nb.Avatar = contracts.BotAvatar{Shape: prof.Shape, Color: legacyToIndex(prof.Color), LegacyColor: prof.Color}
	}
	created, err := s.createBot(ctx, nb, true)
	if errors.Is(err, contracts.ErrConflict) {
		return get() // another caller created it first
	}
	return created, err
}

var _ contracts.DefaultBotSwitcher = (*Store)(nil)

// SetDefaultBot makes botID the user's default bot in one transaction: threads
// and tasks with an empty bot_id are stamped with the old default's id first
// (so they stay with it), then the flag moves (old cleared before new is set so
// bots_user_default_idx holds) and agent_profiles mirrors the new default for
// the legacy /api/agent view.
func (s *Store) SetDefaultBot(ctx context.Context, userID, botID string) (contracts.Bot, contracts.Bot, error) {
	if err := validateUserID(userID); err != nil {
		return contracts.Bot{}, contracts.Bot{}, err
	}
	if _, err := s.DefaultBot(ctx, userID); err != nil { // make sure an old default exists
		return contracts.Bot{}, contracts.Bot{}, err
	}
	var out, prev contracts.Bot
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockUserBots(ctx, tx, userID); err != nil {
			return err
		}
		nb, err := scanBot(tx.QueryRow(ctx,
			`SELECT `+botCols+` FROM bots WHERE user_id = $1 AND id = $2 FOR UPDATE`, userID, botID))
		if err != nil {
			return err
		}
		if nb.IsDefault {
			out, prev = nb, nb
			return nil
		}
		if nb.ArchivedAt != nil {
			return fmt.Errorf("%w: bot is archived", contracts.ErrConflict)
		}
		var oldID string
		if err := tx.QueryRow(ctx, `SELECT id FROM bots WHERE user_id = $1 AND is_default`, userID).Scan(&oldID); err != nil {
			return err
		}
		if prev, err = scanBot(tx.QueryRow(ctx, `SELECT `+botCols+` FROM bots WHERE user_id = $1 AND id = $2`, userID, oldID)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE threads SET bot_id = $2 WHERE user_id = $1 AND bot_id = ''`, userID, oldID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET bot_id = $2 WHERE user_id = $1 AND bot_id = ''`, userID, oldID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE bots SET is_default = false, updated_at = $2 WHERE user_id = $1 AND is_default`, userID, nowSec()); err != nil {
			return err
		}
		if out, err = scanBot(tx.QueryRow(ctx,
			`UPDATE bots SET is_default = true, project_id = '', updated_at = $3 WHERE user_id = $1 AND id = $2 RETURNING `+botCols,
			userID, botID, nowSec())); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO agent_profiles(user_id, name, shape, color, updated_at) VALUES($1,$2,$3,$4,$5)
			 ON CONFLICT (user_id) DO UPDATE SET
			   name = EXCLUDED.name, shape = EXCLUDED.shape, color = EXCLUDED.color, updated_at = EXCLUDED.updated_at`,
			userID, out.Name, out.Avatar.Shape, profileColor(out.Avatar), nowSec())
		return err
	})
	if err != nil {
		return contracts.Bot{}, contracts.Bot{}, mapErr("set default bot", err)
	}
	return out, prev, nil
}

// ---- folders ----

func scanBotFolder(r pgx.Row) (contracts.BotFolder, error) {
	var f contracts.BotFolder
	if err := r.Scan(&f.ID, &f.UserID, &f.Name, &f.Sort, &f.Collapsed); err != nil {
		return contracts.BotFolder{}, mapErr("scan bot folder", err)
	}
	return f, nil
}

// ListBotFolders returns the user's folders ordered by sort, then creation.
func (s *Store) ListBotFolders(ctx context.Context, userID string) ([]contracts.BotFolder, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+botFolderCols+` FROM bot_folders WHERE user_id = $1 ORDER BY sort ASC, ord ASC`, userID)
	if err != nil {
		return nil, mapErr("list bot folders", err)
	}
	defer rows.Close()
	out := []contracts.BotFolder{}
	for rows.Next() {
		f, err := scanBotFolder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, mapErr("list bot folders", rows.Err())
}

// SaveBotFolder creates (ID == "") or updates a folder of f.UserID; updating
// an unknown id (or another user's) returns ErrNotFound.
func (s *Store) SaveBotFolder(ctx context.Context, f contracts.BotFolder) (contracts.BotFolder, error) {
	if err := validateUserID(f.UserID); err != nil {
		return contracts.BotFolder{}, err
	}
	if f.ID == "" {
		f.ID = newID()
		return scanBotFolder(s.pool.QueryRow(ctx,
			`INSERT INTO bot_folders(`+botFolderCols+`) VALUES($1,$2,$3,$4,$5) RETURNING `+botFolderCols,
			f.ID, f.UserID, f.Name, f.Sort, f.Collapsed))
	}
	return scanBotFolder(s.pool.QueryRow(ctx,
		`UPDATE bot_folders SET name = $3, sort = $4, collapsed = $5 WHERE user_id = $1 AND id = $2
		 RETURNING `+botFolderCols, f.UserID, f.ID, f.Name, f.Sort, f.Collapsed))
}

// DeleteBotFolder removes a folder; its bots move to Unassigned (""). Absent:
// ErrNotFound.
func (s *Store) DeleteBotFolder(ctx context.Context, userID, folderID string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM bot_folders WHERE user_id = $1 AND id = $2`, userID, folderID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return contracts.ErrNotFound
		}
		_, err = tx.Exec(ctx,
			`UPDATE bots SET folder_id = '', updated_at = $3 WHERE user_id = $1 AND folder_id = $2`,
			userID, folderID, nowSec())
		return err
	})
	return mapErr("delete bot folder", err)
}
