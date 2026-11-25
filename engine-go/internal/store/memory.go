package store

// memory.go implements contracts.MemoryStore for SQLite (docs/autonomy-contract.md
// 7.1): user-scoped shared memories (FTS5 + 384-dim float32 BLOB embeddings in
// the chunk store's encodeVec format, cosine in Go over an FTS/recency
// prefilter), a small temporal knowledge graph (entities, edges, mentions) and live
// notes boards. Tables live in control.db (the embedding worker scans across
// users) and are created lazily (pattern: admin.go / missions.go). The
// Postgres twin is pg/memory.go + pg/migrations/024_shared_memory.sql.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/memcore"
)

var _ contracts.MemoryStore = (*Store)(nil)

const schemaMemory = `
CREATE TABLE IF NOT EXISTS memories(
  rid           INTEGER PRIMARY KEY AUTOINCREMENT,
  id            TEXT NOT NULL UNIQUE,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id    TEXT NOT NULL DEFAULT '',
  thread_id     TEXT NOT NULL DEFAULT '',
  node_id       TEXT NOT NULL DEFAULT '',
  agent_id      TEXT NOT NULL DEFAULT '',
  task_id       TEXT NOT NULL DEFAULT '',
  session_id    TEXT NOT NULL DEFAULT '',
  kind          TEXT NOT NULL,
  text          TEXT NOT NULL,
  text_hash     TEXT NOT NULL,
  tags          TEXT NOT NULL DEFAULT '[]',
  importance    INTEGER NOT NULL DEFAULT 3,
  source        TEXT NOT NULL DEFAULT '',
  valid_from    INTEGER NOT NULL,
  valid_to      INTEGER,
  superseded_by TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  embedding     BLOB,
  emb_dims      INTEGER NOT NULL DEFAULT 0,
  embed_model   TEXT NOT NULL DEFAULT '',
  emb_skip      INTEGER NOT NULL DEFAULT 0,
  bot_id        TEXT NOT NULL DEFAULT '',
  scope         TEXT NOT NULL DEFAULT 'shared',
  last_used_at  INTEGER NOT NULL DEFAULT 0,
  last_decay_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_memories_user_updated ON memories(user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_memories_needs_emb ON memories(created_at) WHERE valid_to IS NULL;

CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
  text, content='memories', content_rowid='rid', tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER IF NOT EXISTS memories_fts_ai AFTER INSERT ON memories BEGIN
  INSERT INTO memories_fts(rowid, text) VALUES (new.rid, new.text);
END;
CREATE TRIGGER IF NOT EXISTS memories_fts_ad AFTER DELETE ON memories BEGIN
  INSERT INTO memories_fts(memories_fts, rowid, text) VALUES ('delete', old.rid, old.text);
END;
CREATE TRIGGER IF NOT EXISTS memories_fts_au AFTER UPDATE OF text ON memories BEGIN
  INSERT INTO memories_fts(memories_fts, rowid, text) VALUES ('delete', old.rid, old.text);
  INSERT INTO memories_fts(rowid, text) VALUES (new.rid, new.text);
END;

CREATE TABLE IF NOT EXISTS mem_entities(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  name_key   TEXT NOT NULL,
  type       TEXT NOT NULL DEFAULT '',
  aliases    TEXT NOT NULL DEFAULT '[]',
  summary    TEXT NOT NULL DEFAULT '',
  summary_memory_id TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  UNIQUE(user_id, type, name_key)
);
CREATE INDEX IF NOT EXISTS idx_mem_entities_user_updated ON mem_entities(user_id, updated_at);

CREATE TABLE IF NOT EXISTS mem_edges(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  src        TEXT NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  dst        TEXT NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  rel        TEXT NOT NULL,
  memory_id  TEXT NOT NULL DEFAULT '',
  valid_from INTEGER NOT NULL,
  valid_to   INTEGER,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mem_edges_src ON mem_edges(src);
CREATE INDEX IF NOT EXISTS idx_mem_edges_dst ON mem_edges(dst);
CREATE INDEX IF NOT EXISTS idx_mem_edges_memory ON mem_edges(user_id, memory_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_mem_edges_current ON mem_edges(user_id, src, dst, rel) WHERE valid_to IS NULL;

CREATE TABLE IF NOT EXISTS mem_mentions(
  memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
  entity_id TEXT NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  user_id   TEXT NOT NULL,
  PRIMARY KEY (memory_id, entity_id)
);
CREATE INDEX IF NOT EXISTS idx_mem_mentions_entity ON mem_mentions(entity_id);

CREATE TABLE IF NOT EXISTS notes(
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  board_id   TEXT NOT NULL,
  author     TEXT NOT NULL DEFAULT '',
  author_kind TEXT NOT NULL DEFAULT 'agent',
  text       TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_board ON notes(user_id, board_id, created_at);
CREATE INDEX IF NOT EXISTS idx_memories_superseded_by ON memories(user_id, superseded_by) WHERE superseded_by <> '';
CREATE INDEX IF NOT EXISTS idx_memories_thread ON memories(user_id, thread_id) WHERE thread_id <> '';
`

// memoryColumnAdds bring a control.db whose memory tables predate a column up
// to date ("duplicate column": it is there already; "no such table": the
// table is created with it by schemaMemory).
var memoryColumnAdds = []string{
	`ALTER TABLE mem_entities ADD COLUMN summary_memory_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE notes ADD COLUMN author_kind TEXT NOT NULL DEFAULT 'agent'`,
	`ALTER TABLE memories ADD COLUMN bot_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE memories ADD COLUMN scope TEXT NOT NULL DEFAULT 'shared'`,
	`ALTER TABLE memories ADD COLUMN last_used_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE memories ADD COLUMN last_decay_at INTEGER NOT NULL DEFAULT 0`,
}

// memScopeKeySQL is the dedup scope of a row: the bot id for bot-private
// memories, the empty string for shared ones (memcore.ScopeKey in SQL).
const memScopeKeySQL = `(CASE WHEN scope = 'bot' THEN bot_id ELSE '' END)`

// memoryScopeIndexes runs after schemaMemory (the columns exist by then): the
// per-(user, scope-bot, text) dedup index replaces the Phase 3 per-user one.
const memoryScopeIndexes = `
CREATE UNIQUE INDEX IF NOT EXISTS ux_memories_current_scope_hash
  ON memories(user_id, (CASE WHEN scope = 'bot' THEN bot_id ELSE '' END), text_hash) WHERE valid_to IS NULL;
DROP INDEX IF EXISTS ux_memories_current_hash;
CREATE INDEX IF NOT EXISTS idx_memories_user_bot ON memories(user_id, bot_id) WHERE bot_id <> '';
`

var (
	memorySchemaDone sync.Map // *Store -> struct{}
	memorySchemaMu   sync.Mutex
)

// memdb returns control.db with the memory tables guaranteed to exist.
func (s *Store) memdb(ctx context.Context) (*sql.DB, error) {
	if _, ok := memorySchemaDone.Load(s); ok {
		return s.control, nil
	}
	memorySchemaMu.Lock()
	defer memorySchemaMu.Unlock()
	if _, ok := memorySchemaDone.Load(s); ok {
		return s.control, nil
	}
	for _, q := range memoryColumnAdds {
		if _, err := s.control.ExecContext(ctx, q); err != nil &&
			!strings.Contains(err.Error(), "duplicate column") && !strings.Contains(err.Error(), "no such table") {
			return nil, fmt.Errorf("store: migrate memory schema: %w", err)
		}
	}
	if _, err := s.control.ExecContext(ctx, schemaMemory); err != nil {
		return nil, fmt.Errorf("store: apply memory schema: %w", err)
	}
	if _, err := s.control.ExecContext(ctx, memoryScopeIndexes); err != nil {
		return nil, fmt.Errorf("store: apply memory scope indexes: %w", err)
	}
	memorySchemaDone.Store(s, struct{}{})
	return s.control, nil
}

const memCols = `id, user_id, project_id, thread_id, node_id, agent_id, task_id, session_id,
  kind, text, tags, importance, source, valid_from, valid_to, superseded_by,
  created_at, updated_at, embed_model, (embedding IS NOT NULL), scope, bot_id, last_used_at`

func scanMemory(r rowScanner, extra ...any) (contracts.Memory, error) {
	var m contracts.Memory
	var tags string
	var validTo sql.NullInt64
	var hasEmb int
	dest := []any{&m.ID, &m.UserID, &m.ProjectID, &m.ThreadID, &m.NodeID, &m.AgentID,
		&m.TaskID, &m.SessionID, &m.Kind, &m.Text, &tags, &m.Importance, &m.Source,
		&m.ValidFrom, &validTo, &m.SupersededBy, &m.CreatedAt, &m.UpdatedAt,
		&m.EmbedModel, &hasEmb, &m.Scope, &m.BotID, &m.LastUsedAt}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return m, err
	}
	m.Tags = memcore.DecodeStrings([]byte(tags))
	m.ValidTo = validTo.Int64
	m.HasEmbedding = hasEmb != 0
	return m, nil
}

func checkMemoryInput(m contracts.Memory) error {
	if err := validateUserID(m.UserID); err != nil {
		return err
	}
	if !contracts.ValidMemoryKind(m.Kind) {
		return fmt.Errorf("store: invalid memory kind %q", m.Kind)
	}
	if memcore.Normalise(m.Text) == "" {
		return errors.New("store: memory text is empty")
	}
	if len(m.Embedding) > 0 && !memcore.ValidVector(m.Embedding) {
		return fmt.Errorf("store: memory embedding must be %d finite floats", memcore.Dim)
	}
	if !contracts.ValidMemoryScope(m.Scope) {
		return fmt.Errorf("store: invalid memory scope %q", m.Scope)
	}
	if m.Scope == contracts.MemScopeBot && m.BotID == "" {
		return errors.New("store: a bot-private memory needs a bot id")
	}
	return nil
}

// AddMemory inserts a memory or bumps the current duplicate (see contract).
func (s *Store) AddMemory(ctx context.Context, m contracts.Memory) (string, bool, error) {
	if err := checkMemoryInput(m); err != nil {
		return "", false, err
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return "", false, err
	}
	now := time.Now().UnixMilli()
	imp := memcore.Importance(m.Importance)
	hash := memcore.Hash(m.Text)
	scope := memcore.Scope(m.Scope)
	sk := memcore.ScopeKey(scope, m.BotID)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()

	bump := func(id string) (string, bool, error) {
		if _, err := tx.ExecContext(ctx,
			`UPDATE memories SET updated_at = ?, importance = max(importance, ?) WHERE id = ?`,
			now, imp, id); err != nil {
			return "", false, fmt.Errorf("store: bump memory: %w", err)
		}
		return id, true, tx.Commit()
	}

	var dupID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM memories WHERE user_id = ? AND text_hash = ? AND valid_to IS NULL AND `+memScopeKeySQL+` = ?`,
		m.UserID, hash, sk).Scan(&dupID)
	switch {
	case err == nil:
		return bump(dupID)
	case !errors.Is(err, sql.ErrNoRows):
		return "", false, fmt.Errorf("store: dedup lookup: %w", err)
	}

	if len(m.Embedding) > 0 {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, embedding FROM memories
			 WHERE user_id = ? AND valid_to IS NULL AND embedding IS NOT NULL AND emb_dims = ? AND embed_model = ?
			   AND `+memScopeKeySQL+` = ?
			 ORDER BY updated_at DESC LIMIT 500`,
			m.UserID, len(m.Embedding), m.EmbedModel, sk)
		if err != nil {
			return "", false, fmt.Errorf("store: dedup cosine: %w", err)
		}
		best, bestID := 0.0, ""
		for rows.Next() {
			var id string
			var b []byte
			if err := rows.Scan(&id, &b); err != nil {
				rows.Close()
				return "", false, err
			}
			if c := memcore.Cosine(m.Embedding, memcore.DecodeF32(b)); c > best {
				best, bestID = c, id
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", false, err
		}
		if best >= memcore.DedupCosine {
			return bump(bestID)
		}
	}

	id := newID()
	validFrom := m.ValidFrom
	if validFrom <= 0 {
		validFrom = now
	}
	var emb any
	model := ""
	if len(m.Embedding) > 0 {
		emb, model = encodeVec(m.Embedding), m.EmbedModel
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memories(id, user_id, project_id, thread_id,
	   node_id, agent_id, task_id, session_id, kind, text, text_hash, tags, importance, source,
	   valid_from, created_at, updated_at, embedding, emb_dims, embed_model, scope, bot_id)
	   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, m.UserID, m.ProjectID, m.ThreadID, m.NodeID, m.AgentID, m.TaskID, m.SessionID,
		m.Kind, strings.TrimSpace(m.Text), hash, memcore.EncodeStrings(m.Tags), imp, m.Source,
		validFrom, now, now, emb, len(m.Embedding), model, scope, m.BotID); err != nil {
		if isForeignKeyErr(err) {
			return "", false, contracts.ErrNotFound
		}
		return "", false, fmt.Errorf("store: insert memory: %w", err)
	}
	return id, false, tx.Commit()
}

func isForeignKeyErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

// GetMemory returns one of the user's memories.
func (s *Store) GetMemory(ctx context.Context, userID, id string) (contracts.Memory, error) {
	db, err := s.memdb(ctx)
	if err != nil {
		return contracts.Memory{}, err
	}
	m, err := scanMemory(db.QueryRowContext(ctx,
		`SELECT `+memCols+` FROM memories WHERE user_id = ? AND id = ?`, userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Memory{}, contracts.ErrNotFound
	}
	return m, err
}

// memFilter builds the shared WHERE clause (always prefixed with user_id = ?).
func memFilter(userID string, projectID string, includeGlobal bool, kinds []string, since, asOf int64, allValid bool) (string, []any) {
	w := []string{"m.user_id = ?"}
	args := []any{userID}
	switch {
	case allValid:
	case asOf > 0:
		w = append(w, "m.valid_from <= ? AND (m.valid_to IS NULL OR m.valid_to > ?)")
		args = append(args, asOf, asOf)
	default:
		w = append(w, "m.valid_to IS NULL")
	}
	if projectID != "" {
		if includeGlobal {
			w = append(w, "(m.project_id = ? OR m.project_id = '')")
		} else {
			w = append(w, "m.project_id = ?")
		}
		args = append(args, projectID)
	}
	if len(kinds) > 0 {
		w = append(w, "m.kind IN ("+placeholders(len(kinds))+")")
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	if since > 0 {
		w = append(w, "m.updated_at >= ?")
		args = append(args, since)
	}
	return strings.Join(w, " AND "), args
}

// memScopeFilter narrows a query to what one bot's run may see (see
// contracts.MemorySearch.BotID/OwnOnly). Columns are aliased m.
func memScopeFilter(botID string, ownOnly bool) (string, []any) {
	switch {
	case botID == "":
		return "", nil
	case ownOnly:
		return " AND m.scope = 'bot' AND m.bot_id = ?", []any{botID}
	}
	return " AND (m.scope <> 'bot' OR m.bot_id = ?)", []any{botID}
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// collectIDs runs q and returns the first column in order.
func collectIDs(ctx context.Context, db *sql.DB, q string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SearchMemories: prefilter (FTS top 200 + recent 200 [+ expansion 200]),
// cosine in Go over the prefiltered rows, RRF fusion (memcore.Fuse).
func (s *Store) SearchMemories(ctx context.Context, userID, query string, emb []float32, o contracts.MemorySearch) ([]contracts.Memory, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if len(emb) > 0 && !memcore.ValidVector(emb) {
		return nil, fmt.Errorf("store: query embedding must be %d finite floats", memcore.Dim)
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	k := memcore.SearchK(o.K)
	where, wargs := memFilter(userID, o.ProjectID, o.IncludeGlobal, o.Kinds, o.Since, o.AsOf, false)
	sw, sargs := memScopeFilter(o.BotID, o.OwnOnly)
	where, wargs = where+sw, append(wargs, sargs...)
	toks := memcore.Tokens(query)
	match := buildFTSMatch(query) // same FTS5 query builder as the chunk store
	capN := memcore.CandidateCap

	ftsRank := map[string]int{}
	expRank := map[string]int{}
	var order []string
	seen := map[string]bool{}
	add := func(ids []string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				order = append(order, id)
			}
		}
	}

	if match != "" {
		ids, err := collectIDs(ctx, db, `SELECT m.id FROM memories_fts JOIN memories m ON m.rid = memories_fts.rowid
			WHERE memories_fts MATCH ? AND `+where+` ORDER BY bm25(memories_fts) LIMIT ?`,
			append(append([]any{match}, wargs...), capN)...)
		if err != nil {
			return nil, fmt.Errorf("store: memory fts: %w", err)
		}
		for i, id := range ids {
			ftsRank[id] = i + 1
		}
		add(ids)
	}
	if o.Expand && len(toks) > 0 {
		padded := " " + strings.Join(toks, " ") + " "
		ents, err := collectIDs(ctx, db, `SELECT e.id FROM mem_entities e WHERE e.user_id = ? AND (
			instr(?, ' ' || e.name_key || ' ') > 0 OR EXISTS (
			  SELECT 1 FROM json_each(e.aliases) a WHERE instr(?, ' ' || lower(a.value) || ' ') > 0))
			LIMIT 50`, userID, padded, padded)
		if err != nil {
			return nil, fmt.Errorf("store: memory expand entities: %w", err)
		}
		if len(ents) > 0 {
			args := []any{}
			for _, e := range ents {
				args = append(args, e)
			}
			args = append(append(args, wargs...), capN)
			ids, err := collectIDs(ctx, db, `SELECT m.id FROM mem_mentions mm JOIN memories m ON m.id = mm.memory_id
				WHERE mm.entity_id IN (`+placeholders(len(ents))+`) AND `+where+`
				GROUP BY m.id ORDER BY count(*) DESC, max(m.updated_at) DESC LIMIT ?`, args...)
			if err != nil {
				return nil, fmt.Errorf("store: memory expand: %w", err)
			}
			for i, id := range ids {
				expRank[id] = i + 1
			}
			add(ids)
		}
	}
	if len(emb) > 0 || match == "" {
		ids, err := collectIDs(ctx, db, `SELECT m.id FROM memories m WHERE `+where+
			` ORDER BY m.updated_at DESC LIMIT ?`, append(wargs, capN)...)
		if err != nil {
			return nil, fmt.Errorf("store: memory recent: %w", err)
		}
		add(ids)
	}
	if len(order) == 0 {
		return []contracts.Memory{}, nil
	}

	// Load the candidates (with embeddings for the Go cosine).
	args := []any{userID}
	for _, id := range order {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT `+memCols+`, embedding, emb_dims FROM memories
		WHERE user_id = ? AND id IN (`+placeholders(len(order))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: memory load: %w", err)
	}
	byID := map[string]contracts.Memory{}
	embs := map[string][]float32{}
	for rows.Next() {
		var b []byte
		var dims int
		m, err := scanMemory(rows, &b, &dims)
		if err != nil {
			rows.Close()
			return nil, err
		}
		byID[m.ID] = m
		if len(emb) > 0 && dims == len(emb) && (o.EmbedModel == "" || m.EmbedModel == o.EmbedModel) {
			if v := memcore.DecodeF32(b); v != nil {
				embs[m.ID] = v
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var vecRank map[string]int
	if len(emb) > 0 {
		vecRank = memcore.RankByCosine(emb, embs)
	}
	cands := make([]memcore.Candidate, 0, len(byID))
	for _, id := range order {
		m, ok := byID[id]
		if !ok {
			continue
		}
		cands = append(cands, memcore.Candidate{ID: id, FTSRank: ftsRank[id], VecRank: vecRank[id],
			ExpandRank: expRank[id], UpdatedAt: m.UpdatedAt, Importance: m.Importance})
	}
	ids, scores := memcore.Fuse(cands, time.Now(), k)
	out := make([]contracts.Memory, 0, len(ids))
	for _, id := range ids {
		m := byID[id]
		m.Score = scores[id]
		out = append(out, m)
	}
	return out, nil
}

// ListMemories browses the user's memories, newest updated first.
func (s *Store) ListMemories(ctx context.Context, userID string, q contracts.MemoryList) ([]contracts.Memory, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 500 {
		limit = 500
	}
	where, args := memFilter(userID, q.ProjectID, false, q.Kinds, 0, 0, q.AllValid)
	if q.Scope != "" {
		where += " AND m.scope = ?"
		args = append(args, q.Scope)
	}
	if q.BotID != "" {
		where += " AND m.bot_id = ?"
		args = append(args, q.BotID)
	}
	if q.Before > 0 {
		where += " AND m.updated_at < ?"
		args = append(args, q.Before)
	}
	rows, err := db.QueryContext(ctx, `SELECT `+memCols+` FROM memories m WHERE `+where+
		` ORDER BY m.updated_at DESC, m.rid DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: list memories: %w", err)
	}
	defer rows.Close()
	out := []contracts.Memory{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteMemory hard-deletes one of the user's memories and what was derived
// from it (see contracts.MemoryStore).
func (s *Store) DeleteMemory(ctx context.Context, userID, id string) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := purgeMemories(ctx, tx, userID, []string{id})
	if err != nil {
		return err
	}
	if n == 0 {
		return contracts.ErrNotFound
	}
	return tx.Commit()
}

// supersedeEdgeWindow (ms): an edge of a superseded memory closed at most this
// long before the memory's valid_to was closed by that supersession
// (memory.Service closes the edge, then supersedes the memory).
const supersedeEdgeWindow = 5000

// purgeMemories deletes the user's memories ids inside tx with everything
// derived from them: mentions, the edges extracted from them and entity
// summaries taken from them. What a deleted CURRENT memory superseded is
// reopened (with the edges that supersession closed), unless its text is
// current again as another memory; what a deleted superseded memory had
// superseded is handed to its successor. Returns how many rows were deleted.
func purgeMemories(ctx context.Context, tx *sql.Tx, userID string, ids []string) (int, error) {
	now := time.Now().UnixMilli()
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	deleted := 0
	touched := map[string]bool{} // entities the deleted memories mentioned or linked
	for _, id := range ids {
		var validTo sql.NullInt64
		var succ string
		err := tx.QueryRowContext(ctx, `SELECT valid_to, superseded_by FROM memories WHERE user_id = ? AND id = ?`,
			userID, id).Scan(&validTo, &succ)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("store: delete memory: %w", err)
		}
		if gone[succ] {
			succ = "" // the successor is deleted too
		}
		ents, err := txIDs(ctx, tx, `SELECT entity_id FROM mem_mentions WHERE user_id = ? AND memory_id = ?
			UNION SELECT src FROM mem_edges WHERE user_id = ? AND memory_id = ?
			UNION SELECT dst FROM mem_edges WHERE user_id = ? AND memory_id = ?`, userID, id, userID, id, userID, id)
		if err != nil {
			return 0, fmt.Errorf("store: delete memory entities: %w", err)
		}
		for _, e := range ents {
			touched[e] = true
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE user_id = ? AND id = ?`, userID, id); err != nil {
			return 0, fmt.Errorf("store: delete memory: %w", err)
		}
		deleted++
		for _, q := range []string{
			`DELETE FROM mem_mentions WHERE user_id = ? AND memory_id = ?`,
			`DELETE FROM mem_edges WHERE user_id = ? AND memory_id = ?`,
			`UPDATE mem_entities SET summary = '', summary_memory_id = '' WHERE user_id = ? AND summary_memory_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, userID, id); err != nil {
				return 0, fmt.Errorf("store: delete memory derived rows: %w", err)
			}
		}
		if validTo.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE memories SET superseded_by = ? WHERE user_id = ? AND superseded_by = ?`,
				succ, userID, id); err != nil {
				return 0, err
			}
			continue
		}
		type prior struct {
			id      string
			validTo int64
		}
		var priors []prior
		rows, err := tx.QueryContext(ctx, `SELECT id, valid_to FROM memories WHERE user_id = ? AND superseded_by = ? AND valid_to IS NOT NULL`,
			userID, id)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var p prior
			if err := rows.Scan(&p.id, &p.validTo); err != nil {
				rows.Close()
				return 0, err
			}
			if !gone[p.id] {
				priors = append(priors, p)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, p := range priors {
			res, err := tx.ExecContext(ctx, `UPDATE memories SET valid_to = NULL, superseded_by = '', updated_at = ?
				WHERE user_id = ? AND id = ? AND NOT EXISTS (
				  SELECT 1 FROM memories c WHERE c.user_id = memories.user_id AND c.text_hash = memories.text_hash AND c.valid_to IS NULL
				    AND (CASE WHEN c.scope = 'bot' THEN c.bot_id ELSE '' END) = (CASE WHEN memories.scope = 'bot' THEN memories.bot_id ELSE '' END))`,
				now, userID, p.id)
			if err != nil {
				return 0, fmt.Errorf("store: reopen memory: %w", err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
			edgeIDs, err := txIDs(ctx, tx, `SELECT id FROM mem_edges WHERE user_id = ? AND memory_id = ? AND valid_to IS NOT NULL
				AND valid_to BETWEEN ? AND ?`, userID, p.id, p.validTo-supersedeEdgeWindow, p.validTo)
			if err != nil {
				return 0, err
			}
			for _, eid := range edgeIDs {
				if _, err := tx.ExecContext(ctx, `UPDATE mem_edges SET valid_to = NULL WHERE user_id = ? AND id = ? AND NOT EXISTS (
					SELECT 1 FROM mem_edges c WHERE c.user_id = mem_edges.user_id AND c.src = mem_edges.src AND c.dst = mem_edges.dst
					  AND c.rel = mem_edges.rel AND c.valid_to IS NULL)`, userID, eid); err != nil {
					return 0, fmt.Errorf("store: reopen edge: %w", err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE memories SET superseded_by = '' WHERE user_id = ? AND superseded_by = ?`, userID, id); err != nil {
			return 0, err
		}
	}
	for e := range touched {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mem_entities WHERE user_id = ? AND id = ?`+orphanEntityCond, userID, e); err != nil {
			return 0, fmt.Errorf("store: prune entity: %w", err)
		}
	}
	return deleted, nil
}

// orphanEntityCond: no memory mentions the entity and no edge (current or
// closed) touches it.
const orphanEntityCond = ` AND NOT EXISTS (SELECT 1 FROM mem_mentions mm WHERE mm.entity_id = mem_entities.id)
	AND NOT EXISTS (SELECT 1 FROM mem_edges s WHERE s.src = mem_entities.id)
	AND NOT EXISTS (SELECT 1 FROM mem_edges d WHERE d.dst = mem_entities.id)`

// orphanSweepGrace (ms): the one-off sweep leaves entities younger than this
// alone (an extraction upserts an entity, then links its mention).
const orphanSweepGrace = 10 * 60 * 1000

var orphanSweepDone sync.Map // *Store -> struct{}

// sweepOrphanEntities prunes, once per Store, the entities left behind by
// deletes from before purgeMemories pruned them. Best effort.
func (s *Store) sweepOrphanEntities(ctx context.Context, db *sql.DB) {
	if _, loaded := orphanSweepDone.LoadOrStore(s, struct{}{}); loaded {
		return
	}
	cutoff := time.Now().UnixMilli() - orphanSweepGrace
	_, _ = db.ExecContext(ctx, `DELETE FROM mem_entities WHERE updated_at < ?`+orphanEntityCond, cutoff)
}

func txIDs(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// deleteThreadMemory removes a deleted thread's shared memories (with their
// derived graph rows, purgeMemories) and its notes: the thread's own board and
// the boards of the thread's tasks.
func (s *Store) deleteThreadMemory(ctx context.Context, userID, threadID string) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := txIDs(ctx, tx, `SELECT id FROM memories WHERE user_id = ? AND thread_id = ?`, userID, threadID)
	if err != nil {
		return fmt.Errorf("store: thread memories: %w", err)
	}
	if _, err := purgeMemories(ctx, tx, userID, ids); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notes WHERE user_id = ? AND (board_id = ? OR board_id IN (
		SELECT id FROM tasks WHERE user_id = ? AND thread_id = ?))`, userID, threadID, userID, threadID); err != nil {
		return fmt.Errorf("store: thread notes: %w", err)
	}
	return tx.Commit()
}

// SupersedeMemory ends oldID's validity now.
func (s *Store) SupersedeMemory(ctx context.Context, userID, oldID, newID string) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	if newID != "" {
		nw, err := s.GetMemory(ctx, userID, newID)
		if err != nil {
			return err
		}
		old, err := s.GetMemory(ctx, userID, oldID)
		if err != nil {
			return err
		}
		if contracts.MemoryTrust(nw.Source) < contracts.MemoryTrust(old.Source) {
			return contracts.ErrConflict
		}
	}
	now := time.Now().UnixMilli()
	res, err := db.ExecContext(ctx, `UPDATE memories SET valid_to = ?, superseded_by = ?, updated_at = ?
		WHERE user_id = ? AND id = ? AND valid_to IS NULL`, now, newID, now, userID, oldID)
	if err != nil {
		return fmt.Errorf("store: supersede memory: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// SetMemoryEmbedding stores (or, with an empty emb, skips) a row's embedding.
func (s *Store) SetMemoryEmbedding(ctx context.Context, id, model string, emb []float32) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	var res sql.Result
	if len(emb) == 0 {
		res, err = db.ExecContext(ctx, `UPDATE memories SET embedding = NULL, emb_dims = 0, embed_model = ?, emb_skip = 1 WHERE id = ?`, model, id)
	} else {
		if !memcore.ValidVector(emb) {
			return fmt.Errorf("store: memory embedding must be %d finite floats", memcore.Dim)
		}
		res, err = db.ExecContext(ctx, `UPDATE memories SET embedding = ?, emb_dims = ?, embed_model = ?, emb_skip = 0 WHERE id = ?`,
			encodeVec(emb), len(emb), model, id)
	}
	if err != nil {
		return fmt.Errorf("store: set memory embedding: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// MemoriesMissingEmbedding is the embedding worker's queue (oldest first).
func (s *Store) MemoriesMissingEmbedding(ctx context.Context, userID, model string, limit int) ([]contracts.Memory, error) {
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	w := "valid_to IS NULL AND "
	args := []any{}
	if model == "" {
		w += "embedding IS NULL AND emb_skip = 0"
	} else {
		w += "((embedding IS NULL AND (emb_skip = 0 OR embed_model <> ?)) OR (embedding IS NOT NULL AND embed_model <> ?))"
		args = append(args, model, model)
	}
	if userID != "" {
		w += " AND user_id = ?"
		args = append(args, userID)
	}
	rows, err := db.QueryContext(ctx, `SELECT `+memCols+` FROM memories WHERE `+w+
		` ORDER BY created_at, rid LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: memories missing embedding: %w", err)
	}
	defer rows.Close()
	out := []contracts.Memory{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- knowledge graph ----

const entCols = `id, user_id, name, type, aliases, summary, summary_memory_id, updated_at`

func scanEntity(r rowScanner) (contracts.MemEntity, error) {
	var e contracts.MemEntity
	var aliases string
	if err := r.Scan(&e.ID, &e.UserID, &e.Name, &e.Type, &aliases, &e.Summary, &e.SummaryMemoryID, &e.UpdatedAt); err != nil {
		return e, err
	}
	e.Aliases = memcore.DecodeStrings([]byte(aliases))
	return e, nil
}

// UpsertEntity inserts or merges by (user, type, normalised name).
func (s *Store) UpsertEntity(ctx context.Context, e contracts.MemEntity) (contracts.MemEntity, error) {
	if err := validateUserID(e.UserID); err != nil {
		return contracts.MemEntity{}, err
	}
	key := memcore.NameKey(e.Name)
	if key == "" {
		return contracts.MemEntity{}, errors.New("store: entity name is empty")
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return contracts.MemEntity{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return contracts.MemEntity{}, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	typ := strings.TrimSpace(e.Type)
	old, err := scanEntity(tx.QueryRowContext(ctx, `SELECT `+entCols+` FROM mem_entities
		WHERE user_id = ? AND type = ? AND name_key = ?`, e.UserID, typ, key))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		e.ID, e.Type, e.Name, e.UpdatedAt = newID(), typ, strings.TrimSpace(e.Name), now
		e.Aliases = memcore.MergeAliases(e.Name, nil, e.Aliases)
		if strings.TrimSpace(e.Summary) == "" {
			e.Summary, e.SummaryMemoryID = "", ""
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mem_entities(id, user_id, name, name_key, type, aliases, summary, summary_memory_id, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, e.ID, e.UserID, e.Name, key, e.Type,
			memcore.EncodeStrings(e.Aliases), e.Summary, e.SummaryMemoryID, now); err != nil {
			if isForeignKeyErr(err) {
				return contracts.MemEntity{}, contracts.ErrNotFound
			}
			return contracts.MemEntity{}, fmt.Errorf("store: insert entity: %w", err)
		}
		return e, tx.Commit()
	case err != nil:
		return contracts.MemEntity{}, err
	}
	old.Aliases = memcore.MergeAliases(old.Name, old.Aliases, e.Aliases)
	if strings.TrimSpace(e.Summary) != "" {
		old.Summary, old.SummaryMemoryID = e.Summary, e.SummaryMemoryID
	}
	old.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `UPDATE mem_entities SET aliases = ?, summary = ?, summary_memory_id = ?, updated_at = ? WHERE id = ?`,
		memcore.EncodeStrings(old.Aliases), old.Summary, old.SummaryMemoryID, now, old.ID); err != nil {
		return contracts.MemEntity{}, fmt.Errorf("store: update entity: %w", err)
	}
	return old, tx.Commit()
}

// SearchEntities matches name/aliases by substring.
func (s *Store) SearchEntities(ctx context.Context, userID, q string, limit int) ([]contracts.MemEntity, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	s.sweepOrphanEntities(ctx, db)
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var rows *sql.Rows
	if key := memcore.NameKey(q); key == "" {
		rows, err = db.QueryContext(ctx, `SELECT `+entCols+` FROM mem_entities WHERE user_id = ?
			ORDER BY updated_at DESC LIMIT ?`, userID, limit)
	} else {
		pat := "%" + memcore.LikeEscape(key) + "%"
		rows, err = db.QueryContext(ctx, `SELECT `+entCols+` FROM mem_entities e WHERE user_id = ? AND (
			name_key LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM json_each(e.aliases) a WHERE lower(a.value) LIKE ? ESCAPE '\'))
			ORDER BY (name_key = ?) DESC, updated_at DESC LIMIT ?`, userID, pat, pat, key, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("store: search entities: %w", err)
	}
	defer rows.Close()
	out := []contracts.MemEntity{}
	for rows.Next() {
		e, err := scanEntity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ownsEntities(ctx context.Context, db *sql.DB, userID string, ids ...string) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM mem_entities WHERE user_id = ? AND id IN (`+
		placeholders(len(ids))+`)`, append([]any{userID}, toAny(ids)...)...).Scan(&n); err != nil {
		return err
	}
	uniq := map[string]bool{}
	for _, id := range ids {
		uniq[id] = true
	}
	if n != len(uniq) {
		return contracts.ErrNotFound
	}
	return nil
}

func toAny(v []string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

// AddEdge stores (or reuses) a current relation between two entities.
func (s *Store) AddEdge(ctx context.Context, e contracts.MemEdge) (string, error) {
	if err := validateUserID(e.UserID); err != nil {
		return "", err
	}
	e.Rel = strings.TrimSpace(e.Rel)
	if e.Rel == "" || e.Src == "" || e.Dst == "" {
		return "", errors.New("store: edge needs src, dst and rel")
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return "", err
	}
	if err := s.ownsEntities(ctx, db, e.UserID, e.Src, e.Dst); err != nil {
		return "", err
	}
	if e.MemoryID != "" {
		if _, err := s.GetMemory(ctx, e.UserID, e.MemoryID); err != nil {
			return "", err
		}
	}
	var id string
	err = db.QueryRowContext(ctx, `SELECT id FROM mem_edges WHERE user_id = ? AND src = ? AND dst = ? AND rel = ? AND valid_to IS NULL`,
		e.UserID, e.Src, e.Dst, e.Rel).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	now := time.Now().UnixMilli()
	if e.ValidFrom <= 0 {
		e.ValidFrom = now
	}
	id = newID()
	if _, err := db.ExecContext(ctx, `INSERT INTO mem_edges(id, user_id, src, dst, rel, memory_id, valid_from, created_at)
		VALUES(?,?,?,?,?,?,?,?)`, id, e.UserID, e.Src, e.Dst, e.Rel, e.MemoryID, e.ValidFrom, now); err != nil {
		return "", fmt.Errorf("store: insert edge: %w", err)
	}
	return id, nil
}

// InvalidateEdge ends a current edge's validity.
func (s *Store) InvalidateEdge(ctx context.Context, userID, edgeID string, at int64) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	res, err := db.ExecContext(ctx, `UPDATE mem_edges SET valid_to = ? WHERE user_id = ? AND id = ? AND valid_to IS NULL`, at, userID, edgeID)
	if err != nil {
		return fmt.Errorf("store: invalidate edge: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// Neighbours returns the edges touching entityID and the entities across them.
func (s *Store) Neighbours(ctx context.Context, userID, entityID string, asOf int64, limit int) ([]contracts.MemEntity, []contracts.MemEdge, error) {
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := s.ownsEntities(ctx, db, userID, entityID); err != nil {
		return nil, nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	valid := "valid_to IS NULL"
	args := []any{userID, entityID, entityID}
	if asOf > 0 {
		valid = "valid_from <= ? AND (valid_to IS NULL OR valid_to > ?)"
		args = append(args, asOf, asOf)
	}
	rows, err := db.QueryContext(ctx, `SELECT id, user_id, src, dst, rel, memory_id, valid_from, valid_to, created_at
		FROM mem_edges WHERE user_id = ? AND (src = ? OR dst = ?) AND `+valid+`
		ORDER BY created_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, nil, fmt.Errorf("store: neighbours: %w", err)
	}
	edges := []contracts.MemEdge{}
	other := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var e contracts.MemEdge
		var vt sql.NullInt64
		if err := rows.Scan(&e.ID, &e.UserID, &e.Src, &e.Dst, &e.Rel, &e.MemoryID, &e.ValidFrom, &vt, &e.CreatedAt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		e.ValidTo = vt.Int64
		edges = append(edges, e)
		o := e.Dst
		if o == entityID {
			o = e.Src
		}
		if !seen[o] {
			seen[o] = true
			other = append(other, o)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	ents := []contracts.MemEntity{}
	if len(other) == 0 {
		return ents, edges, nil
	}
	erows, err := db.QueryContext(ctx, `SELECT `+entCols+` FROM mem_entities WHERE user_id = ? AND id IN (`+
		placeholders(len(other))+`)`, append([]any{userID}, toAny(other)...)...)
	if err != nil {
		return nil, nil, err
	}
	defer erows.Close()
	for erows.Next() {
		e, err := scanEntity(erows)
		if err != nil {
			return nil, nil, err
		}
		ents = append(ents, e)
	}
	return ents, edges, erows.Err()
}

// LinkMention records memory -> entity (idempotent).
func (s *Store) LinkMention(ctx context.Context, userID, memoryID, entityID string) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	if _, err := s.GetMemory(ctx, userID, memoryID); err != nil {
		return err
	}
	if err := s.ownsEntities(ctx, db, userID, entityID); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO mem_mentions(memory_id, entity_id, user_id) VALUES(?,?,?)`,
		memoryID, entityID, userID)
	return err
}

// ---- notes boards ----

// AddNote appends a note to a board.
func (s *Store) AddNote(ctx context.Context, n contracts.Note) (string, error) {
	if err := validateUserID(n.UserID); err != nil {
		return "", err
	}
	if n.BoardID == "" || strings.TrimSpace(n.Text) == "" {
		return "", errors.New("store: note needs board and text")
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return "", err
	}
	id := newID()
	kind := n.AuthorKind
	if kind == "" {
		kind = contracts.NoteAuthorAgent
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO notes(id, user_id, board_id, author, author_kind, text, created_at) VALUES(?,?,?,?,?,?,?)`,
		id, n.UserID, n.BoardID, n.Author, kind, n.Text, time.Now().UnixMilli()); err != nil {
		if isForeignKeyErr(err) {
			return "", contracts.ErrNotFound
		}
		return "", fmt.Errorf("store: add note: %w", err)
	}
	return id, nil
}

// DeleteNote removes one note of the user's board.
func (s *Store) DeleteNote(ctx context.Context, userID, boardID, id string) error {
	db, err := s.memdb(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM notes WHERE user_id = ? AND board_id = ? AND id = ?`, userID, boardID, id)
	if err != nil {
		return fmt.Errorf("store: delete note: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ListNotes returns the newest `limit` notes of a board, oldest first.
func (s *Store) ListNotes(ctx context.Context, userID, boardID string, limit int) ([]contracts.Note, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.memdb(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 1000 {
		limit = 1000
	}
	rows, err := db.QueryContext(ctx, `SELECT id, user_id, board_id, author, author_kind, text, created_at FROM (
		SELECT rowid AS r, * FROM notes WHERE user_id = ? AND board_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?)
		ORDER BY created_at, r`, userID, boardID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list notes: %w", err)
	}
	defer rows.Close()
	out := []contracts.Note{}
	for rows.Next() {
		var n contracts.Note
		if err := rows.Scan(&n.ID, &n.UserID, &n.BoardID, &n.Author, &n.AuthorKind, &n.Text, &n.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
