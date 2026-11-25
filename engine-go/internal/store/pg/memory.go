package pg

// memory.go implements contracts.MemoryStore (docs/autonomy-contract.md 7.1).
// Tables: migrations/024_shared_memory.sql. memories.embedding is halfvec(384)
// (same format as memory_chunks; HNSW-ranked here) when the migration could
// use pgvector, else bytea float32 ranked in Go over an FTS + recency
// prefilter. Fusion and scoring are shared with SQLite (store/memcore).

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/memcore"
)

var _ contracts.MemoryStore = (*Store)(nil)

// memVecMode caches, per Store, whether memories.embedding is halfvec.
var memVecMode sync.Map // *Store -> bool

func (s *Store) memHalfvec(ctx context.Context) (bool, error) {
	if v, ok := memVecMode.Load(s); ok {
		return v.(bool), nil
	}
	var typ string
	err := s.pool.QueryRow(ctx, `SELECT format_type(atttypid, atttypmod) FROM pg_attribute
		WHERE attrelid = 'memories'::regclass AND attname = 'embedding' AND NOT attisdropped`).Scan(&typ)
	if err != nil {
		return false, fmt.Errorf("store: memories embedding column: %w", err)
	}
	hv := strings.HasPrefix(typ, "halfvec")
	memVecMode.Store(s, hv)
	return hv, nil
}

// pargs builds dense $n placeholders.
type pargs struct{ a []any }

func (p *pargs) add(v any) string {
	p.a = append(p.a, v)
	return "$" + strconv.Itoa(len(p.a))
}

const memCols = `m.id, m.user_id, m.project_id, m.thread_id, m.node_id, m.agent_id, m.task_id, m.session_id,
  m.kind, m.text, m.tags, m.importance, m.source, m.valid_from, m.valid_to, m.superseded_by,
  m.created_at, m.updated_at, m.embed_model, (m.embedding IS NOT NULL), m.scope, m.bot_id, m.last_used_at`

func scanMemory(r pgx.Row, extra ...any) (contracts.Memory, error) {
	var m contracts.Memory
	var tags []byte
	var imp int16
	var validTo *int64
	dest := []any{&m.ID, &m.UserID, &m.ProjectID, &m.ThreadID, &m.NodeID, &m.AgentID,
		&m.TaskID, &m.SessionID, &m.Kind, &m.Text, &tags, &imp, &m.Source,
		&m.ValidFrom, &validTo, &m.SupersededBy, &m.CreatedAt, &m.UpdatedAt,
		&m.EmbedModel, &m.HasEmbedding, &m.Scope, &m.BotID, &m.LastUsedAt}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return m, err
	}
	m.Tags = memcore.DecodeStrings(tags)
	m.Importance = int(imp)
	if validTo != nil {
		m.ValidTo = *validTo
	}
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
		return fmt.Errorf("store: memory embedding must be %d finite floats", EmbeddingDim)
	}
	if !contracts.ValidMemoryScope(m.Scope) {
		return fmt.Errorf("store: invalid memory scope %q", m.Scope)
	}
	if m.Scope == contracts.MemScopeBot && m.BotID == "" {
		return errors.New("store: a bot-private memory needs a bot id")
	}
	return nil
}

// memScopeKeySQL is the dedup scope of a memory row (memcore.ScopeKey in SQL);
// it is the expression of memories_current_scope_hash_idx (migration 031).
const memScopeKeySQL = `(CASE WHEN scope = 'bot' THEN bot_id ELSE '' END)`

// embArg is the SQL expression + value for an embedding in the active mode.
func embArg(p *pargs, hv bool, emb []float32) (string, error) {
	if hv {
		lit, err := vecLiteral(emb)
		if err != nil {
			return "", err
		}
		return p.add(lit) + "::text::halfvec", nil
	}
	return p.add(encodeF32(emb)), nil
}

// encodeF32 is the bytea fallback format (little-endian float32, as the
// SQLite store's encodeVec / sqlite-vec).
func encodeF32(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

// AddMemory inserts or bumps the current duplicate (see contracts.MemoryStore).
func (s *Store) AddMemory(ctx context.Context, m contracts.Memory) (string, bool, error) {
	if err := checkMemoryInput(m); err != nil {
		return "", false, err
	}
	hv, err := s.memHalfvec(ctx)
	if err != nil {
		return "", false, err
	}
	now := time.Now().UnixMilli()
	imp := memcore.Importance(m.Importance)
	hash := memcore.Hash(m.Text)
	scope := memcore.Scope(m.Scope)
	sk := memcore.ScopeKey(scope, m.BotID)
	var id string
	var dup bool
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		bump := func(bid string) error {
			id, dup = bid, true
			_, err := tx.Exec(ctx, `UPDATE memories SET updated_at = $1, importance = GREATEST(importance, $2) WHERE id = $3`,
				now, imp, bid)
			return err
		}
		if len(m.Embedding) > 0 {
			// Near-duplicate (cosine >= 0.95, same model) among current memories.
			var p pargs
			uP, mP, skP := p.add(m.UserID), p.add(m.EmbedModel), p.add(sk)
			if hv {
				e, err := embArg(&p, hv, m.Embedding)
				if err != nil {
					return err
				}
				var bid string
				var sim float64
				err = tx.QueryRow(ctx, `SELECT id, 1 - (embedding <=> `+e+`) FROM memories
					WHERE user_id = `+uP+` AND valid_to IS NULL AND embedding IS NOT NULL AND embed_model = `+mP+`
					  AND `+memScopeKeySQL+` = `+skP+`
					ORDER BY embedding <=> `+e+` LIMIT 1`, p.a...).Scan(&bid, &sim)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if err == nil && sim >= memcore.DedupCosine {
					return bump(bid)
				}
			} else {
				rows, err := tx.Query(ctx, `SELECT id, embedding FROM memories
					WHERE user_id = `+uP+` AND valid_to IS NULL AND embedding IS NOT NULL AND embed_model = `+mP+`
					  AND `+memScopeKeySQL+` = `+skP+`
					ORDER BY updated_at DESC LIMIT 500`, p.a...)
				if err != nil {
					return err
				}
				best, bestID := 0.0, ""
				for rows.Next() {
					var bid string
					var b []byte
					if err := rows.Scan(&bid, &b); err != nil {
						rows.Close()
						return err
					}
					if c := memcore.Cosine(m.Embedding, memcore.DecodeF32(b)); c > best {
						best, bestID = c, bid
					}
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return err
				}
				if best >= memcore.DedupCosine {
					return bump(bestID)
				}
			}
		}

		validFrom := m.ValidFrom
		if validFrom <= 0 {
			validFrom = now
		}
		var p pargs
		vals := []string{p.add(newID()), p.add(m.UserID), p.add(m.ProjectID), p.add(m.ThreadID),
			p.add(m.NodeID), p.add(m.AgentID), p.add(m.TaskID), p.add(m.SessionID), p.add(m.Kind),
			p.add(strings.TrimSpace(m.Text)), p.add(hash), p.add(memcore.EncodeStrings(m.Tags)) + "::jsonb",
			p.add(imp), p.add(m.Source), p.add(validFrom), p.add(now), p.add(now)}
		embSQL, model := "NULL", ""
		if len(m.Embedding) > 0 {
			e, err := embArg(&p, hv, m.Embedding)
			if err != nil {
				return err
			}
			embSQL, model = e, m.EmbedModel
		}
		vals = append(vals, embSQL, p.add(model), p.add(scope), p.add(m.BotID))
		nowP, impP := p.add(now), p.add(imp)
		return tx.QueryRow(ctx, `INSERT INTO memories(id, user_id, project_id, thread_id, node_id, agent_id,
			task_id, session_id, kind, text, text_hash, tags, importance, source, valid_from, created_at,
			updated_at, embedding, embed_model, scope, bot_id) VALUES(`+strings.Join(vals, ",")+`)
			ON CONFLICT (user_id, (CASE WHEN scope = 'bot' THEN bot_id ELSE '' END), text_hash) WHERE valid_to IS NULL DO UPDATE
			  SET updated_at = `+nowP+`, importance = GREATEST(memories.importance, `+impP+`)
			RETURNING id, (xmax <> 0)`, p.a...).Scan(&id, &dup)
	})
	if err != nil {
		return "", false, mapErr("add memory", err)
	}
	return id, dup, nil
}

// GetMemory returns one of the user's memories.
func (s *Store) GetMemory(ctx context.Context, userID, id string) (contracts.Memory, error) {
	m, err := scanMemory(s.pool.QueryRow(ctx, `SELECT `+memCols+` FROM memories m WHERE m.user_id = $1 AND m.id = $2`, userID, id))
	if err != nil {
		return contracts.Memory{}, mapErr("get memory", err)
	}
	return m, nil
}

// memFilter appends the shared WHERE clause (user scope first).
func memFilter(p *pargs, userID, projectID string, includeGlobal bool, kinds []string, since, asOf int64, allValid bool) string {
	w := []string{"m.user_id = " + p.add(userID)}
	switch {
	case allValid:
	case asOf > 0:
		a := p.add(asOf)
		w = append(w, "m.valid_from <= "+a+" AND (m.valid_to IS NULL OR m.valid_to > "+a+")")
	default:
		w = append(w, "m.valid_to IS NULL")
	}
	if projectID != "" {
		pp := p.add(projectID)
		if includeGlobal {
			w = append(w, "(m.project_id = "+pp+" OR m.project_id = '')")
		} else {
			w = append(w, "m.project_id = "+pp)
		}
	}
	if len(kinds) > 0 {
		w = append(w, "m.kind = ANY("+p.add(kinds)+"::text[])")
	}
	if since > 0 {
		w = append(w, "m.updated_at >= "+p.add(since))
	}
	return strings.Join(w, " AND ")
}

// searchWhere is memFilter plus the bot scope of a bot's run (see
// contracts.MemorySearch.BotID/OwnOnly).
func searchWhere(p *pargs, userID string, o contracts.MemorySearch) string {
	w := memFilter(p, userID, o.ProjectID, o.IncludeGlobal, o.Kinds, o.Since, o.AsOf, false)
	switch {
	case o.BotID == "":
	case o.OwnOnly:
		w += " AND m.scope = 'bot' AND m.bot_id = " + p.add(o.BotID)
	default:
		w += " AND (m.scope <> 'bot' OR m.bot_id = " + p.add(o.BotID) + ")"
	}
	return w
}

func queryIDs(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, sql string, args []any) ([]string, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// SearchMemories: FTS top 200 (+ HNSW top 200 or recent 200 with Go cosine)
// (+ 1-hop entity expansion), fused with RRF (memcore.Fuse).
func (s *Store) SearchMemories(ctx context.Context, userID, query string, emb []float32, o contracts.MemorySearch) ([]contracts.Memory, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if len(emb) > 0 && !memcore.ValidVector(emb) {
		return nil, fmt.Errorf("store: query embedding must be %d finite floats", EmbeddingDim)
	}
	hv, err := s.memHalfvec(ctx)
	if err != nil {
		return nil, err
	}
	k := memcore.SearchK(o.K)
	capN := memcore.CandidateCap
	text := ftsOr(query) // same websearch query builder as HybridSearch
	toks := memcore.Tokens(query)

	ftsRank, vecRank, expRank := map[string]int{}, map[string]int{}, map[string]int{}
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
	rank := func(dst map[string]int, ids []string) {
		for i, id := range ids {
			dst[id] = i + 1
		}
		add(ids)
	}

	var byID map[string]contracts.Memory
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if text != "" {
			var p pargs
			where := searchWhere(&p, userID, o)
			tq := p.add(text)
			ids, err := queryIDs(ctx, tx, `SELECT m.id FROM memories m, websearch_to_tsquery('simple', `+tq+`::text) AS q(query)
				WHERE `+where+` AND m.tsv @@ q.query ORDER BY ts_rank_cd(m.tsv, q.query) DESC, m.id LIMIT `+p.add(capN), p.a)
			if err != nil {
				return fmt.Errorf("memory fts: %w", err)
			}
			rank(ftsRank, ids)
		}
		if o.Expand && len(toks) > 0 {
			var p pargs
			where := searchWhere(&p, userID, o)
			padded := p.add(" " + strings.Join(toks, " ") + " ")
			ids, err := queryIDs(ctx, tx, `WITH ents AS (
				  SELECT e.id FROM mem_entities e WHERE e.user_id = $1 AND (
				    strpos(`+padded+`, ' ' || e.name_key || ' ') > 0 OR EXISTS (
				      SELECT 1 FROM jsonb_array_elements_text(e.aliases) a(v) WHERE strpos(`+padded+`, ' ' || lower(a.v) || ' ') > 0))
				  LIMIT 50)
				SELECT m.id FROM mem_mentions mm JOIN ents ON ents.id = mm.entity_id JOIN memories m ON m.id = mm.memory_id
				WHERE `+where+` GROUP BY m.id ORDER BY count(*) DESC, max(m.updated_at) DESC LIMIT `+p.add(capN), p.a)
			if err != nil {
				return fmt.Errorf("memory expand: %w", err)
			}
			rank(expRank, ids)
		}
		if len(emb) > 0 && hv {
			if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.ef_search', $1, true)`, strconv.Itoa(max(hnswEfSearch, capN))); err != nil {
				return err
			}
			if s.iterativeScan {
				if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.iterative_scan', 'relaxed_order', true)`); err != nil {
					return err
				}
			}
			var p pargs
			where := searchWhere(&p, userID, o)
			if o.EmbedModel != "" {
				where += " AND m.embed_model = " + p.add(o.EmbedModel)
			}
			e, err := embArg(&p, hv, emb)
			if err != nil {
				return err
			}
			ids, err := queryIDs(ctx, tx, `SELECT m.id FROM memories m WHERE `+where+` AND m.embedding IS NOT NULL
				ORDER BY m.embedding <=> `+e+` LIMIT `+p.add(capN), p.a)
			if err != nil {
				return fmt.Errorf("memory vector: %w", err)
			}
			rank(vecRank, ids)
		}
		if (len(emb) > 0 && !hv) || text == "" {
			var p pargs
			where := searchWhere(&p, userID, o)
			ids, err := queryIDs(ctx, tx, `SELECT m.id FROM memories m WHERE `+where+
				` ORDER BY m.updated_at DESC LIMIT `+p.add(capN), p.a)
			if err != nil {
				return fmt.Errorf("memory recent: %w", err)
			}
			add(ids)
		}
		if len(order) == 0 {
			return nil
		}
		// Load candidates; the bytea mode also loads embeddings for Go cosine.
		embCol := "NULL::bytea"
		if len(emb) > 0 && !hv {
			embCol = "m.embedding"
		}
		rows, err := tx.Query(ctx, `SELECT `+memCols+`, `+embCol+` FROM memories m
			WHERE m.user_id = $1 AND m.id = ANY($2::text[])`, userID, order)
		if err != nil {
			return fmt.Errorf("memory load: %w", err)
		}
		defer rows.Close()
		byID = map[string]contracts.Memory{}
		embs := map[string][]float32{}
		for rows.Next() {
			var b []byte
			m, err := scanMemory(rows, &b)
			if err != nil {
				return err
			}
			byID[m.ID] = m
			if b != nil && (o.EmbedModel == "" || m.EmbedModel == o.EmbedModel) {
				if v := memcore.DecodeF32(b); len(v) == len(emb) {
					embs[m.ID] = v
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(emb) > 0 && !hv {
			vecRank = memcore.RankByCosine(emb, embs)
		}
		return nil
	})
	if err != nil {
		return nil, mapErr("search memories", err)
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
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 500 {
		limit = 500
	}
	var p pargs
	where := memFilter(&p, userID, q.ProjectID, false, q.Kinds, 0, 0, q.AllValid)
	if q.Scope != "" {
		where += " AND m.scope = " + p.add(q.Scope)
	}
	if q.BotID != "" {
		where += " AND m.bot_id = " + p.add(q.BotID)
	}
	if q.Before > 0 {
		where += " AND m.updated_at < " + p.add(q.Before)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+memCols+` FROM memories m WHERE `+where+
		` ORDER BY m.updated_at DESC, m.id DESC LIMIT `+p.add(limit), p.a...)
	if err != nil {
		return nil, mapErr("list memories", err)
	}
	return collectMemories(rows)
}

func collectMemories(rows pgx.Rows) ([]contracts.Memory, error) {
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
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		n, err := purgeMemories(ctx, tx, userID, []string{id})
		if err != nil {
			return err
		}
		if n == 0 {
			return contracts.ErrNotFound
		}
		return nil
	})
	return mapErr("delete memory", err)
}

// supersedeEdgeWindow (ms): an edge of a superseded memory closed at most this
// long before the memory's valid_to was closed by that supersession.
const supersedeEdgeWindow = 5000

// purgeMemories is the SQLite store's purgeMemories (store/memory.go) for pg:
// delete ids with their mentions, edges and entity summaries; reopen what a
// deleted current memory superseded (and the edges that closed with it);
// hand what a deleted superseded memory superseded to its successor.
func purgeMemories(ctx context.Context, tx pgx.Tx, userID string, ids []string) (int, error) {
	now := time.Now().UnixMilli()
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	deleted := 0
	touched := map[string]bool{} // entities the deleted memories mentioned or linked
	for _, id := range ids {
		var validTo *int64
		var succ string
		err := tx.QueryRow(ctx, `SELECT valid_to, superseded_by FROM memories WHERE user_id = $1 AND id = $2`,
			userID, id).Scan(&validTo, &succ)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if gone[succ] {
			succ = ""
		}
		ents, err := queryIDs(ctx, tx, `SELECT entity_id FROM mem_mentions WHERE user_id = $1 AND memory_id = $2
			UNION SELECT src FROM mem_edges WHERE user_id = $1 AND memory_id = $2
			UNION SELECT dst FROM mem_edges WHERE user_id = $1 AND memory_id = $2`, []any{userID, id})
		if err != nil {
			return 0, err
		}
		for _, e := range ents {
			touched[e] = true
		}
		if _, err := tx.Exec(ctx, `DELETE FROM memories WHERE user_id = $1 AND id = $2`, userID, id); err != nil {
			return 0, err
		}
		deleted++
		for _, q := range []string{
			`DELETE FROM mem_mentions WHERE user_id = $1 AND memory_id = $2`,
			`DELETE FROM mem_edges WHERE user_id = $1 AND memory_id = $2`,
			`UPDATE mem_entities SET summary = '', summary_memory_id = '' WHERE user_id = $1 AND summary_memory_id = $2`,
		} {
			if _, err := tx.Exec(ctx, q, userID, id); err != nil {
				return 0, err
			}
		}
		if validTo != nil {
			if _, err := tx.Exec(ctx, `UPDATE memories SET superseded_by = $1 WHERE user_id = $2 AND superseded_by = $3`,
				succ, userID, id); err != nil {
				return 0, err
			}
			continue
		}
		type prior struct {
			id      string
			validTo int64
		}
		rows, err := tx.Query(ctx, `SELECT id, valid_to FROM memories WHERE user_id = $1 AND superseded_by = $2 AND valid_to IS NOT NULL`,
			userID, id)
		if err != nil {
			return 0, err
		}
		priors, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (prior, error) {
			var p prior
			err := r.Scan(&p.id, &p.validTo)
			return p, err
		})
		if err != nil {
			return 0, err
		}
		for _, p := range priors {
			if gone[p.id] {
				continue
			}
			tag, err := tx.Exec(ctx, `UPDATE memories m SET valid_to = NULL, superseded_by = '', updated_at = $1
				WHERE m.user_id = $2 AND m.id = $3 AND NOT EXISTS (
				  SELECT 1 FROM memories c WHERE c.user_id = m.user_id AND c.text_hash = m.text_hash AND c.valid_to IS NULL
				    AND (CASE WHEN c.scope = 'bot' THEN c.bot_id ELSE '' END) = (CASE WHEN m.scope = 'bot' THEN m.bot_id ELSE '' END))`,
				now, userID, p.id)
			if err != nil {
				return 0, err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			edgeIDs, err := queryIDs(ctx, tx, `SELECT id FROM mem_edges WHERE user_id = $1 AND memory_id = $2 AND valid_to IS NOT NULL
				AND valid_to BETWEEN $3 AND $4`, []any{userID, p.id, p.validTo - supersedeEdgeWindow, p.validTo})
			if err != nil {
				return 0, err
			}
			for _, eid := range edgeIDs {
				if _, err := tx.Exec(ctx, `UPDATE mem_edges e SET valid_to = NULL WHERE e.user_id = $1 AND e.id = $2 AND NOT EXISTS (
					SELECT 1 FROM mem_edges c WHERE c.user_id = e.user_id AND c.src = e.src AND c.dst = e.dst
					  AND c.rel = e.rel AND c.valid_to IS NULL)`, userID, eid); err != nil {
					return 0, err
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE memories SET superseded_by = '' WHERE user_id = $1 AND superseded_by = $2`, userID, id); err != nil {
			return 0, err
		}
	}
	if len(touched) > 0 {
		list := make([]string, 0, len(touched))
		for e := range touched {
			list = append(list, e)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM mem_entities WHERE user_id = $1 AND id = ANY($2)`+orphanEntityCond, userID, list); err != nil {
			return 0, err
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
func (s *Store) sweepOrphanEntities(ctx context.Context) {
	if _, loaded := orphanSweepDone.LoadOrStore(s, struct{}{}); loaded {
		return
	}
	cutoff := time.Now().UnixMilli() - orphanSweepGrace
	_, _ = s.pool.Exec(ctx, `DELETE FROM mem_entities WHERE updated_at < $1`+orphanEntityCond, cutoff)
}

// deleteThreadMemory removes a deleted thread's shared memories (purgeMemories)
// and notes (the thread's board and its tasks' boards) inside tx.
func deleteThreadMemory(ctx context.Context, tx pgx.Tx, userID, threadID string) error {
	ids, err := queryIDs(ctx, tx, `SELECT id FROM memories WHERE user_id = $1 AND thread_id = $2`, []any{userID, threadID})
	if err != nil {
		return err
	}
	if _, err := purgeMemories(ctx, tx, userID, ids); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM notes WHERE user_id = $1 AND (board_id = $2 OR board_id IN (
		SELECT id FROM tasks WHERE user_id = $1 AND thread_id = $2))`, userID, threadID)
	return err
}

// SupersedeMemory ends oldID's validity now.
func (s *Store) SupersedeMemory(ctx context.Context, userID, oldID, newID string) error {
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
	tag, err := s.pool.Exec(ctx, `UPDATE memories SET valid_to = $1, superseded_by = $2, updated_at = $1
		WHERE user_id = $3 AND id = $4 AND valid_to IS NULL`, now, newID, userID, oldID)
	if err != nil {
		return mapErr("supersede memory", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// SetMemoryEmbedding stores (or, with an empty emb, skips) a row's embedding.
func (s *Store) SetMemoryEmbedding(ctx context.Context, id, model string, emb []float32) error {
	hv, err := s.memHalfvec(ctx)
	if err != nil {
		return err
	}
	var p pargs
	var q string
	if len(emb) == 0 {
		q = `UPDATE memories SET embedding = NULL, embed_model = ` + p.add(model) + `, emb_skip = true WHERE id = ` + p.add(id)
	} else {
		if !memcore.ValidVector(emb) {
			return fmt.Errorf("store: memory embedding must be %d finite floats", EmbeddingDim)
		}
		e, err := embArg(&p, hv, emb)
		if err != nil {
			return err
		}
		q = `UPDATE memories SET embedding = ` + e + `, embed_model = ` + p.add(model) + `, emb_skip = false WHERE id = ` + p.add(id)
	}
	tag, err := s.pool.Exec(ctx, q, p.a...)
	if err != nil {
		return mapErr("set memory embedding", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// MemoriesMissingEmbedding is the embedding worker's queue (oldest first).
func (s *Store) MemoriesMissingEmbedding(ctx context.Context, userID, model string, limit int) ([]contracts.Memory, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var p pargs
	w := "m.valid_to IS NULL AND "
	if model == "" {
		w += "m.embedding IS NULL AND NOT m.emb_skip"
	} else {
		mp := p.add(model)
		w += "((m.embedding IS NULL AND (NOT m.emb_skip OR m.embed_model <> " + mp + ")) OR (m.embedding IS NOT NULL AND m.embed_model <> " + mp + "))"
	}
	if userID != "" {
		w += " AND m.user_id = " + p.add(userID)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+memCols+` FROM memories m WHERE `+w+
		` ORDER BY m.created_at, m.id LIMIT `+p.add(limit), p.a...)
	if err != nil {
		return nil, mapErr("memories missing embedding", err)
	}
	return collectMemories(rows)
}

// ---- knowledge graph ----

const entCols = `id, user_id, name, type, aliases, summary, summary_memory_id, updated_at`

func scanEntity(r pgx.Row) (contracts.MemEntity, error) {
	var e contracts.MemEntity
	var aliases []byte
	if err := r.Scan(&e.ID, &e.UserID, &e.Name, &e.Type, &aliases, &e.Summary, &e.SummaryMemoryID, &e.UpdatedAt); err != nil {
		return e, err
	}
	e.Aliases = memcore.DecodeStrings(aliases)
	return e, nil
}

func collectEntities(rows pgx.Rows) ([]contracts.MemEntity, error) {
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

// UpsertEntity inserts or merges by (user, type, normalised name).
func (s *Store) UpsertEntity(ctx context.Context, e contracts.MemEntity) (contracts.MemEntity, error) {
	if err := validateUserID(e.UserID); err != nil {
		return contracts.MemEntity{}, err
	}
	key := memcore.NameKey(e.Name)
	if key == "" {
		return contracts.MemEntity{}, errors.New("store: entity name is empty")
	}
	typ := strings.TrimSpace(e.Type)
	now := time.Now().UnixMilli()
	var out contracts.MemEntity
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		// Lock-or-create: insert a stub, then merge under the row lock.
		name := strings.TrimSpace(e.Name)
		if _, err := tx.Exec(ctx, `INSERT INTO mem_entities(id, user_id, name, name_key, type, aliases, summary, updated_at)
			VALUES($1,$2,$3,$4,$5,'[]','',$6) ON CONFLICT (user_id, type, name_key) DO NOTHING`,
			newID(), e.UserID, name, key, typ, now); err != nil {
			return err
		}
		old, err := scanEntity(tx.QueryRow(ctx, `SELECT `+entCols+` FROM mem_entities
			WHERE user_id = $1 AND type = $2 AND name_key = $3 FOR UPDATE`, e.UserID, typ, key))
		if err != nil {
			return err
		}
		old.Aliases = memcore.MergeAliases(old.Name, old.Aliases, e.Aliases)
		if strings.TrimSpace(e.Summary) != "" {
			old.Summary, old.SummaryMemoryID = e.Summary, e.SummaryMemoryID
		}
		old.UpdatedAt = now
		_, err = tx.Exec(ctx, `UPDATE mem_entities SET aliases = $1::jsonb, summary = $2, summary_memory_id = $3, updated_at = $4 WHERE id = $5`,
			memcore.EncodeStrings(old.Aliases), old.Summary, old.SummaryMemoryID, now, old.ID)
		out = old
		return err
	})
	if err != nil {
		return contracts.MemEntity{}, mapErr("upsert entity", err)
	}
	return out, nil
}

// SearchEntities matches name/aliases by substring.
func (s *Store) SearchEntities(ctx context.Context, userID, q string, limit int) ([]contracts.MemEntity, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	s.sweepOrphanEntities(ctx)
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var rows pgx.Rows
	var err error
	if key := memcore.NameKey(q); key == "" {
		rows, err = s.pool.Query(ctx, `SELECT `+entCols+` FROM mem_entities WHERE user_id = $1
			ORDER BY updated_at DESC LIMIT $2`, userID, limit)
	} else {
		pat := "%" + memcore.LikeEscape(key) + "%"
		rows, err = s.pool.Query(ctx, `SELECT `+entCols+` FROM mem_entities e WHERE user_id = $1 AND (
			name_key LIKE $2 ESCAPE '\' OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(e.aliases) a(v) WHERE lower(a.v) LIKE $2 ESCAPE '\'))
			ORDER BY (name_key = $3) DESC, updated_at DESC LIMIT $4`, userID, pat, key, limit)
	}
	if err != nil {
		return nil, mapErr("search entities", err)
	}
	return collectEntities(rows)
}

func ownsEntities(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, userID string, ids ...string) error {
	uniq := map[string]bool{}
	list := []string{}
	for _, id := range ids {
		if !uniq[id] {
			uniq[id] = true
			list = append(list, id)
		}
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM mem_entities WHERE user_id = $1 AND id = ANY($2::text[])`,
		userID, list).Scan(&n); err != nil {
		return err
	}
	if n != len(list) {
		return contracts.ErrNotFound
	}
	return nil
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
	if err := ownsEntities(ctx, s.pool, e.UserID, e.Src, e.Dst); err != nil {
		return "", mapErr("add edge", err)
	}
	if e.MemoryID != "" {
		if _, err := s.GetMemory(ctx, e.UserID, e.MemoryID); err != nil {
			return "", err
		}
	}
	now := time.Now().UnixMilli()
	if e.ValidFrom <= 0 {
		e.ValidFrom = now
	}
	var id string
	err := s.pool.QueryRow(ctx, `WITH ins AS (
		  INSERT INTO mem_edges(id, user_id, src, dst, rel, memory_id, valid_from, created_at)
		  VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		  ON CONFLICT (user_id, src, dst, rel) WHERE valid_to IS NULL DO NOTHING RETURNING id)
		SELECT id FROM ins UNION ALL
		SELECT id FROM mem_edges WHERE user_id = $2 AND src = $3 AND dst = $4 AND rel = $5 AND valid_to IS NULL
		LIMIT 1`, newID(), e.UserID, e.Src, e.Dst, e.Rel, e.MemoryID, e.ValidFrom, now).Scan(&id)
	if err != nil {
		return "", mapErr("add edge", err)
	}
	return id, nil
}

// InvalidateEdge ends a current edge's validity.
func (s *Store) InvalidateEdge(ctx context.Context, userID, edgeID string, at int64) error {
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	tag, err := s.pool.Exec(ctx, `UPDATE mem_edges SET valid_to = $1 WHERE user_id = $2 AND id = $3 AND valid_to IS NULL`, at, userID, edgeID)
	if err != nil {
		return mapErr("invalidate edge", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// Neighbours returns the edges touching entityID and the entities across them.
func (s *Store) Neighbours(ctx context.Context, userID, entityID string, asOf int64, limit int) ([]contracts.MemEntity, []contracts.MemEdge, error) {
	if err := ownsEntities(ctx, s.pool, userID, entityID); err != nil {
		return nil, nil, mapErr("neighbours", err)
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	var p pargs
	where := "user_id = " + p.add(userID) + " AND (src = " + p.add(entityID) + " OR dst = $2)"
	if asOf > 0 {
		a := p.add(asOf)
		where += " AND valid_from <= " + a + " AND (valid_to IS NULL OR valid_to > " + a + ")"
	} else {
		where += " AND valid_to IS NULL"
	}
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, src, dst, rel, memory_id, valid_from, valid_to, created_at
		FROM mem_edges WHERE `+where+` ORDER BY created_at DESC LIMIT `+p.add(limit), p.a...)
	if err != nil {
		return nil, nil, mapErr("neighbours", err)
	}
	edges := []contracts.MemEdge{}
	other := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var e contracts.MemEdge
		var vt *int64
		if err := rows.Scan(&e.ID, &e.UserID, &e.Src, &e.Dst, &e.Rel, &e.MemoryID, &e.ValidFrom, &vt, &e.CreatedAt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if vt != nil {
			e.ValidTo = *vt
		}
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
	if len(other) == 0 {
		return []contracts.MemEntity{}, edges, nil
	}
	erows, err := s.pool.Query(ctx, `SELECT `+entCols+` FROM mem_entities WHERE user_id = $1 AND id = ANY($2::text[])`, userID, other)
	if err != nil {
		return nil, nil, mapErr("neighbours", err)
	}
	ents, err := collectEntities(erows)
	return ents, edges, err
}

// LinkMention records memory -> entity (idempotent).
func (s *Store) LinkMention(ctx context.Context, userID, memoryID, entityID string) error {
	if _, err := s.GetMemory(ctx, userID, memoryID); err != nil {
		return err
	}
	if err := ownsEntities(ctx, s.pool, userID, entityID); err != nil {
		return mapErr("link mention", err)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO mem_mentions(memory_id, entity_id, user_id) VALUES($1,$2,$3)
		ON CONFLICT DO NOTHING`, memoryID, entityID, userID)
	return mapErr("link mention", err)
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
	id := newID()
	kind := n.AuthorKind
	if kind == "" {
		kind = contracts.NoteAuthorAgent
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO notes(id, user_id, board_id, author, author_kind, text, created_at) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		id, n.UserID, n.BoardID, n.Author, kind, n.Text, time.Now().UnixMilli()); err != nil {
		return "", mapErr("add note", err)
	}
	return id, nil
}

// DeleteNote removes one note of the user's board.
func (s *Store) DeleteNote(ctx context.Context, userID, boardID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM notes WHERE user_id = $1 AND board_id = $2 AND id = $3`, userID, boardID, id)
	if err != nil {
		return mapErr("delete note", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// ListNotes returns the newest `limit` notes of a board, oldest first.
func (s *Store) ListNotes(ctx context.Context, userID, boardID string, limit int) ([]contracts.Note, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 1000 {
		limit = 1000
	}
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, board_id, author, author_kind, text, created_at FROM (
		SELECT * FROM notes WHERE user_id = $1 AND board_id = $2 ORDER BY created_at DESC, ord DESC LIMIT $3) n
		ORDER BY created_at, ord`, userID, boardID, limit)
	if err != nil {
		return nil, mapErr("list notes", err)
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
