package pg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

// Integration tests run against a real Postgres with pgvector (>= 0.5; 0.8 for
// iterative scans). They are skipped unless SYNUS_TEST_DATABASE_URL is set, e.g.
//
//	SYNUS_TEST_DATABASE_URL=postgres://postgres:pw@localhost:5432/synus_test go test ./internal/store/pg/
//
// Each test gets its own throw-away schema (search_path = <schema>,public), so
// tests are isolated and the database is left clean. The role needs CREATE on
// the database and the vector extension must be creatable or already present.

func newTestStore(t *testing.T) *Store {
	t.Helper()
	base := getenvTest()
	if base == "" {
		t.Skip("SYNUS_TEST_DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	schema := "t_" + hex.EncodeToString(rnd[:])

	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// Install pgvector (when available) in public so its types resolve through
	// search_path=<schema>,public and survive per-test schema drops.
	_, _ = admin.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector SCHEMA public`)
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	qv := u.Query()
	qv.Set("search_path", schema+",public")
	u.RawQuery = qv.Encode()

	s, err := Open(ctx, u.String())
	if err != nil {
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close(ctx)
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		s.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close(ctx)
	})
	return s
}

func mkUser(t *testing.T, s *Store, email string) contracts.User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), email, "N", "hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

func TestPG_UsersAndProfile(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "a@example.com")

	if _, err := s.CreateUser(ctx, "a@example.com", "dup", "h"); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("duplicate email err = %v, want ErrEmailTaken", err)
	}
	got, hash, err := s.UserByEmail(ctx, "a@example.com")
	if err != nil || got.ID != u.ID || hash != "hash" {
		t.Fatalf("UserByEmail = %+v %q %v", got, hash, err)
	}
	if _, _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	if _, err := s.UserByID(ctx, "../x"); !errors.Is(err, ErrInvalidUserID) {
		t.Errorf("UserByID bad id err = %v", err)
	}
	if p, err := s.GetAgentProfile(ctx, u.ID); err != nil || p.Exists {
		t.Errorf("fresh profile = %+v %v", p, err)
	}
	want := contracts.AgentProfile{Name: "Iris", Shape: "orb", Color: "#aabbcc"}
	if err := s.SaveAgentProfile(ctx, u.ID, want); err != nil {
		t.Fatal(err)
	}
	want.Name = "Iris2"
	if err := s.SaveAgentProfile(ctx, u.ID, want); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetAgentProfile(ctx, u.ID)
	if !p.Exists || p.Name != "Iris2" || p.Shape != "orb" {
		t.Errorf("profile = %+v", p)
	}
}

func TestPG_ThreadsMessagesDelete(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")

	th, err := s.CreateThread(ctx, a.ID, contracts.Thread{ID: "t1", Title: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	// Same client-chosen id under another tenant must not collide.
	if _, err := s.CreateThread(ctx, b.ID, contracts.Thread{ID: "t1", Title: "other"}); err != nil {
		t.Fatalf("cross-tenant id reuse: %v", err)
	}
	if _, err := s.GetThread(ctx, b.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetThread(ctx, b.ID, "t1"); g.Title != "other" {
		t.Errorf("tenant b sees %q", g.Title)
	}
	for i, role := range []string{"user", "assistant"} {
		if err := s.SaveMessage(ctx, a.ID, contracts.Message{ID: fmt.Sprint("m", i), ThreadID: "t1", Role: role, Content: "c"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveMessage(ctx, a.ID, contracts.Message{ID: "m0", ThreadID: "t1", Role: "user", Content: "edited"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, a.ID, "t1")
	if err != nil || len(msgs) != 2 || msgs[0].Content != "edited" || msgs[1].ID != "m1" {
		t.Fatalf("messages = %+v %v", msgs, err)
	}
	if _, err := s.ListMessages(ctx, b.ID, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("ListMessages unknown thread err = %v", err)
	}
	if ms, _ := s.ListMessages(ctx, b.ID, "t1"); len(ms) != 0 {
		t.Errorf("tenant b sees tenant a messages: %+v", ms)
	}

	_ = s.UpsertChunk(ctx, a.ID, "c1", "t1", "some memory", nil)
	_, _ = s.AppendEvent(ctx, a.ID, contracts.SyncEvent{ThreadID: "t1", Kind: "message", Payload: []byte("{}")})

	// Tenant b cannot delete a's thread; a can.
	if err := s.DeleteThread(ctx, b.ID, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("DeleteThread missing err = %v", err)
	}
	if err := s.DeleteThread(ctx, a.ID, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetThread(ctx, a.ID, "t1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("thread still there: %v", err)
	}
	if hits, _ := s.HybridSearch(ctx, a.ID, "memory", nil, 5); len(hits) != 0 {
		t.Errorf("chunks survived thread delete: %+v", hits)
	}
	if evs, _ := s.EventsSince(ctx, a.ID, 0); len(evs) != 0 {
		t.Errorf("events survived thread delete: %+v", evs)
	}
	if _, err := s.GetThread(ctx, b.ID, "t1"); err != nil {
		t.Errorf("tenant b thread vanished: %v", err)
	}
	// Deleting a's events must not rewind the cursor.
	if seq, _ := s.AppendEvent(ctx, a.ID, contracts.SyncEvent{ThreadID: "x", Kind: "k", Payload: []byte("{}")}); seq != 2 {
		t.Errorf("seq after delete = %d, want 2", seq)
	}
}

func TestPG_EventsPerUserMonotonic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")

	const n = 25
	var wg sync.WaitGroup
	seqs := make(chan int64, 2*n)
	for _, u := range []string{a.ID, b.ID} {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(u string, i int) {
				defer wg.Done()
				seq, err := s.AppendEvent(ctx, u, contracts.SyncEvent{ThreadID: "t", Kind: "k", Payload: []byte(fmt.Sprint(i))})
				if err != nil {
					t.Errorf("AppendEvent: %v", err)
					return
				}
				seqs <- seq
			}(u, i)
		}
	}
	wg.Wait()
	close(seqs)
	if len(seqs) != 2*n {
		t.Fatalf("got %d seqs", len(seqs))
	}
	for _, u := range []string{a.ID, b.ID} {
		evs, err := s.EventsSince(ctx, u, 0)
		if err != nil || len(evs) != n {
			t.Fatalf("EventsSince(%s) = %d events, err %v", u, len(evs), err)
		}
		for i, e := range evs {
			if e.SeqID != int64(i+1) {
				t.Fatalf("user %s event %d has seq %d, want gap-free %d", u, i, e.SeqID, i+1)
			}
		}
		tail, _ := s.EventsSince(ctx, u, int64(n-3))
		if len(tail) != 3 || tail[0].SeqID != int64(n-2) {
			t.Errorf("EventsSince(n-3) = %+v", tail)
		}
	}
	// Payload bytes are preserved exactly.
	if _, err := s.AppendEvent(ctx, a.ID, contracts.SyncEvent{Kind: "k", Payload: []byte(`{"b": 1,  "a":2}`)}); err != nil {
		t.Fatal(err)
	}
	evs, _ := s.EventsSince(ctx, a.ID, n)
	if len(evs) != 1 || string(evs[0].Payload) != `{"b": 1,  "a":2}` {
		t.Errorf("payload = %+v", evs)
	}
	if _, err := s.AppendEvent(ctx, "ghost", contracts.SyncEvent{Kind: "k"}); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("event for unknown user err = %v", err)
	}
}

func unit(dim, hot int) []float32 {
	v := make([]float32, dim)
	v[hot] = 1
	return v
}

func TestPG_HybridSearch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")

	// near: vector match only; kw: keyword match only; both: matches both halves.
	mustUpsert := func(u, id, body string, emb []float32) {
		t.Helper()
		if err := s.UpsertChunk(ctx, u, id, "th", body, emb); err != nil {
			t.Fatal(err)
		}
	}
	if !s.hasVector {
		t.Log("pgvector absent: running full-text-only assertions")
		mustUpsert(a.ID, "kw", "the quick needle in haystack", nil)
		mustUpsert(a.ID, "both", "another needle needle here", unit(EmbeddingDim, 0)) // embedding ignored
		mustUpsert(b.ID, "bsecret", "needle secret of b", nil)
		hits, err := s.HybridSearch(ctx, a.ID, "needle", unit(EmbeddingDim, 0), 5)
		if err != nil || len(hits) != 2 {
			t.Fatalf("fts fallback = %+v %v", hits, err)
		}
		for _, h := range hits {
			if h.ID == "bsecret" {
				t.Fatalf("tenant leak: %+v", hits)
			}
		}
		if none, err := s.HybridSearch(ctx, a.ID, "", unit(EmbeddingDim, 0), 5); err != nil || none != nil {
			t.Errorf("vector-only without pgvector = %+v %v", none, err)
		}
		if err := s.UpsertChunk(ctx, a.ID, "bad", "th", "x", []float32{1, 2}); err == nil {
			t.Error("wrong-dimension embedding accepted")
		}
		return
	}
	mustUpsert(a.ID, "near", "unrelated words one", unit(EmbeddingDim, 0))
	mustUpsert(a.ID, "far", "unrelated words two", unit(EmbeddingDim, 7))
	mustUpsert(a.ID, "kw", "the quick needle in haystack", nil)
	mustUpsert(a.ID, "both", "another needle here", unit(EmbeddingDim, 0))
	mustUpsert(b.ID, "bsecret", "needle secret of b", unit(EmbeddingDim, 0))

	hits, err := s.HybridSearch(ctx, a.ID, "needle", unit(EmbeddingDim, 0), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].ID != "both" {
		t.Fatalf("top hit should be the chunk matching both halves, got %+v", hits)
	}
	for _, h := range hits {
		if h.ID == "bsecret" {
			t.Fatalf("tenant leak: %+v", hits)
		}
		if h.Score <= 0 || math.IsNaN(h.Score) {
			t.Errorf("bad score %+v", h)
		}
	}
	// Top score == vec rank 0 + fts rank 0 contribution at most.
	if max := 2.0 / 60.0; hits[0].Score > max+1e-9 {
		t.Errorf("score %v exceeds RRF bound %v", hits[0].Score, max)
	}
	if len(hits) > 3 {
		t.Errorf("k not honoured: %d", len(hits))
	}

	kwOnly, err := s.HybridSearch(ctx, a.ID, "needle haystack", nil, 5)
	if err != nil || len(kwOnly) == 0 || kwOnly[0].ID != "kw" {
		t.Errorf("keyword-only = %+v %v", kwOnly, err)
	}
	vecOnly, err := s.HybridSearch(ctx, a.ID, "", unit(EmbeddingDim, 7), 1)
	if err != nil || len(vecOnly) != 1 || vecOnly[0].ID != "far" {
		t.Errorf("vector-only = %+v %v", vecOnly, err)
	}
	if none, err := s.HybridSearch(ctx, a.ID, "  ", nil, 5); err != nil || none != nil {
		t.Errorf("no input = %+v %v", none, err)
	}
	// Punctuation / operators must never produce a syntax error.
	if _, err := s.HybridSearch(ctx, a.ID, `"unbalanced (needle -OR & !`, nil, 5); err != nil {
		t.Errorf("hostile query errored: %v", err)
	}
	// Upsert is idempotent and replaces body + embedding.
	mustUpsert(a.ID, "kw", "completely different text", nil)
	if hits, _ := s.HybridSearch(ctx, a.ID, "haystack", nil, 5); len(hits) != 0 {
		t.Errorf("old body still indexed: %+v", hits)
	}
	if err := s.UpsertChunk(ctx, a.ID, "bad", "th", "x", []float32{1, 2}); err == nil {
		t.Error("wrong-dimension embedding accepted")
	}
	if _, err := s.HybridSearch(ctx, "", "q", nil, 1); !errors.Is(err, ErrInvalidUserID) {
		t.Errorf("empty user err = %v", err)
	}
}

func TestPG_NodesAndJoinTokens(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")

	n, err := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "vps", Status: contracts.NodeStatusPendingHostConfirm})
	if err != nil || n.Port != 22 || n.ID == "" || !n.LastSeen.IsZero() {
		t.Fatalf("CreateNode = %+v %v", n, err)
	}
	if _, err := s.GetNode(ctx, b.ID, n.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant GetNode err = %v", err)
	}
	if err := s.DeleteNode(ctx, b.ID, n.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant DeleteNode err = %v", err)
	}
	if err := s.CreateJoinToken(ctx, b.ID, n.ID, "jt-b", time.Now().Add(time.Hour)); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant CreateJoinToken err = %v", err)
	}

	now := time.Now().UTC()
	if err := s.CreateJoinToken(ctx, a.ID, n.ID, "jt1", now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A new token invalidates the previous unused one.
	if err := s.CreateJoinToken(ctx, a.ID, n.ID, "jt2", now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.JoinTokenValid(ctx, "jt1", now); ok {
		t.Error("superseded token still valid")
	}
	if ok, _ := s.JoinTokenValid(ctx, "jt2", now); !ok {
		t.Error("fresh token invalid")
	}
	if ok, _ := s.JoinTokenValid(ctx, "jt2", now.Add(time.Hour)); ok {
		t.Error("expired token valid")
	}
	if has, _ := s.HasRegisteredNode(ctx, a.ID); has {
		t.Error("registered before redeem")
	}

	reg := contracts.NodeRegistration{NodeTokenHash: "nodehash1", PubKey: "PUB", AgentVersion: "1.2", Hostname: "box"}
	if _, err := s.RedeemJoinToken(ctx, "jt2", now.Add(time.Hour), reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Errorf("expired redeem err = %v", err)
	}
	got, err := s.RedeemJoinToken(ctx, "jt2", now, reg)
	if err != nil || got.PubKey != "PUB" || got.Host != "box" || got.LastSeen.IsZero() {
		t.Fatalf("redeem = %+v %v", got, err)
	}
	if _, err := s.RedeemJoinToken(ctx, "jt2", now, reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Errorf("second redeem err = %v", err)
	}
	if _, err := s.RedeemJoinToken(ctx, "unknown", now, reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Errorf("unknown redeem err = %v", err)
	}
	byTok, err := s.NodeByTokenHash(ctx, "nodehash1")
	if err != nil || byTok.ID != n.ID || byTok.UserID != a.ID {
		t.Errorf("NodeByTokenHash = %+v %v", byTok, err)
	}
	if _, err := s.NodeByTokenHash(ctx, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("empty hash err = %v", err)
	}
	if has, _ := s.HasRegisteredNode(ctx, a.ID); !has {
		t.Error("HasRegisteredNode false after register")
	}
	if has, _ := s.HasRegisteredNode(ctx, b.ID); has {
		t.Error("HasRegisteredNode leaked across tenants")
	}

	// Patch.
	name, port, st := "renamed", 2200, contracts.NodeStatusOnline
	seen := now.Truncate(time.Second)
	up, err := s.UpdateNode(ctx, a.ID, n.ID, contracts.NodePatch{
		Name: &name, Port: &port, Status: &st, LastSeen: &seen,
		Resources: &contracts.NodeResources{CPUPct: 12.5, MemUsedMB: 100, MemTotalMB: 200, DiskUsedGB: 1.5, DiskTotalGB: 20},
	})
	if err != nil || up.Name != "renamed" || up.Port != 2200 || up.Resources.CPUPct != 12.5 || up.Host != "box" {
		t.Fatalf("UpdateNode = %+v %v", up, err)
	}
	if _, err := s.UpdateNode(ctx, b.ID, n.ID, contracts.NodePatch{Name: &name}); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant UpdateNode err = %v", err)
	}

	if err := s.MarkAllNodesOffline(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetNode(ctx, a.ID, n.ID); g.Status != contracts.NodeStatusOffline {
		t.Errorf("status after MarkAllNodesOffline = %s", g.Status)
	}
	list, _ := s.ListNodes(ctx, a.ID)
	if len(list) != 1 {
		t.Errorf("ListNodes = %d", len(list))
	}
	if err := s.DeleteNode(ctx, a.ID, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NodeByTokenHash(ctx, "nodehash1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("token survived node delete: %v", err)
	}
}

func TestPG_SecretsLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")
	n1, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n1", Status: "online"})
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: "online"})
	nb, _ := s.CreateNode(ctx, contracts.Node{UserID: b.ID, Name: "nb", Status: "online"})

	countSealed := func() int {
		var c int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM secret_sealed`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Sealing to another tenant's node is rejected and rolls everything back.
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, Kind: "model", Label: "bad"}, map[string]string{nb.ID: "CT"}); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant seal err = %v", err)
	}
	if l, _ := s.ListSecrets(ctx, a.ID); len(l) != 0 {
		t.Errorf("failed create left rows: %+v", l)
	}

	sec, err := s.CreateSecret(ctx,
		contracts.Secret{UserID: a.ID, Kind: "model", Label: "openai", Meta: json.RawMessage(`{"provider":"openai"}`)},
		map[string]string{n1.ID: "CT1", n2.ID: "CT2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.PendingNodes) != 2 || len(sec.Nodes) != 0 {
		t.Errorf("fresh secret nodes: %+v", sec)
	}
	if countSealed() != 2 {
		t.Errorf("sealed rows = %d", countSealed())
	}
	var meta map[string]string
	if err := json.Unmarshal(sec.Meta, &meta); err != nil || meta["provider"] != "openai" {
		t.Errorf("meta = %s", sec.Meta)
	}

	pend, err := s.PendingSecrets(ctx, n1.ID)
	if err != nil || len(pend) != 1 || pend[0].Sealed != "CT1" || pend[0].Secret.ID != sec.ID {
		t.Fatalf("PendingSecrets = %+v %v", pend, err)
	}
	if p, _ := s.PendingSecrets(ctx, nb.ID); len(p) != 0 {
		t.Errorf("other tenant's node sees pending: %+v", p)
	}

	// Ack by the wrong tenant fails; right tenant succeeds and the ciphertext is gone.
	if err := s.AckSecret(ctx, b.ID, n1.ID, sec.ID, true, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant ack err = %v", err)
	}
	if err := s.AckSecret(ctx, a.ID, n1.ID, sec.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if countSealed() != 1 {
		t.Errorf("ciphertext not deleted on ack: %d rows", countSealed())
	}
	if p, _ := s.PendingSecrets(ctx, n1.ID); len(p) != 0 {
		t.Errorf("acked blob still pending: %+v", p)
	}
	// Failure ack: blob dropped, not retried, node not recorded as holder.
	if err := s.AckSecret(ctx, a.ID, n2.ID, sec.ID, false, "disk full"); err != nil {
		t.Fatal(err)
	}
	if countSealed() != 0 {
		t.Errorf("ciphertext survives failed ack: %d", countSealed())
	}
	got, _ := s.GetSecret(ctx, a.ID, sec.ID)
	if len(got.Nodes) != 1 || got.Nodes[0] != n1.ID || len(got.PendingNodes) != 0 {
		t.Errorf("after acks: %+v", got)
	}
	if err := s.AckSecret(ctx, a.ID, n1.ID, "missing", true, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("ack missing err = %v", err)
	}

	if ok, _ := s.HasAckedModel(ctx, a.ID); !ok {
		t.Error("HasAckedModel false")
	}
	if ok, _ := s.HasAckedModel(ctx, b.ID); ok {
		t.Error("HasAckedModel leaked")
	}
	if ok, _ := s.ModelSecretOnNode(ctx, a.ID, sec.ID, n1.ID); !ok {
		t.Error("ModelSecretOnNode(n1) false")
	}
	if ok, _ := s.ModelSecretOnNode(ctx, a.ID, sec.ID, n2.ID); ok {
		t.Error("ModelSecretOnNode(n2) true for errored ack")
	}
	if f, err := s.FirstModelSecretOnNode(ctx, a.ID, n1.ID); err != nil || f.ID != sec.ID {
		t.Errorf("FirstModelSecretOnNode = %+v %v", f, err)
	}
	if _, err := s.FirstModelSecretOnNode(ctx, a.ID, n2.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("FirstModelSecretOnNode(n2) err = %v", err)
	}

	// Update: re-seal marks pending again; label/meta patch.
	lbl := "openai-2"
	up, err := s.UpdateSecret(ctx, a.ID, sec.ID, &lbl, nil, map[string]string{n1.ID: "CT1b"})
	if err != nil || up.Label != "openai-2" || len(up.PendingNodes) != 1 || string(up.Meta) == "" {
		t.Fatalf("UpdateSecret = %+v %v", up, err)
	}
	if countSealed() != 1 {
		t.Errorf("re-seal rows = %d", countSealed())
	}
	if _, err := s.UpdateSecret(ctx, b.ID, sec.ID, &lbl, nil, nil); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant update err = %v", err)
	}
	if _, err := s.GetSecret(ctx, b.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant get err = %v", err)
	}

	// Re-registering a node rotates its key: pending ciphertext is discarded.
	if err := s.CreateJoinToken(ctx, a.ID, n1.ID, "jt", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemJoinToken(ctx, "jt", time.Now(), contracts.NodeRegistration{NodeTokenHash: "h", PubKey: "NEWKEY"}); err != nil {
		t.Fatal(err)
	}
	if countSealed() != 0 {
		t.Errorf("sealed rows after key rotation = %d", countSealed())
	}

	if _, err := s.DeleteSecret(ctx, b.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant delete err = %v", err)
	}
	nodes, err := s.DeleteSecret(ctx, a.ID, sec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0] != n2.ID { // n1's row was dropped by key rotation; n2 remains
		t.Fatalf("DeleteSecret nodes = %v", nodes)
	}
	if pd, _ := s.PendingDeletes(ctx, n2.ID); len(pd) != 1 || pd[0] != sec.ID {
		t.Errorf("PendingDeletes = %v", pd)
	}
	if pd, _ := s.PendingDeletes(ctx, n1.ID); len(pd) != 0 {
		t.Errorf("PendingDeletes(n1) = %v", pd)
	}
	if err := s.AckDelete(ctx, n2.ID, sec.ID); err != nil {
		t.Fatal(err)
	}
	if pd, _ := s.PendingDeletes(ctx, n2.ID); len(pd) != 0 {
		t.Errorf("delete not cleared: %v", pd)
	}
	// Deleting an unknown secret is ErrNotFound.
	if _, err := s.DeleteSecret(ctx, a.ID, "nonexistent"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("delete missing err = %v", err)
	}
	if l, _ := s.ListSecrets(ctx, a.ID); len(l) != 0 {
		t.Errorf("secrets left: %+v", l)
	}
}

func TestPG_Tasks(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")

	t1, err := s.CreateTask(ctx, contracts.Task{UserID: a.ID, ThreadID: "th", NodeID: "n", Title: "one", StartedAt: time.Now().Add(-time.Minute)})
	if err != nil || t1.Status != contracts.TaskQueued {
		t.Fatalf("CreateTask = %+v %v", t1, err)
	}
	t2, _ := s.CreateTask(ctx, contracts.Task{UserID: a.ID, ThreadID: "th", NodeID: "n", Title: "two"})
	if l, _ := s.ListTasks(ctx, a.ID, ""); len(l) != 2 || l[0].ID != t2.ID {
		t.Errorf("ListTasks newest-first broken: %+v", l)
	}
	if l, _ := s.ListTasks(ctx, b.ID, ""); len(l) != 0 {
		t.Errorf("tenant leak: %+v", l)
	}
	if _, err := s.GetTask(ctx, b.ID, t1.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant GetTask err = %v", err)
	}

	run, steps, done := contracts.TaskRunning, 3, contracts.TaskDone
	fin := time.Now()
	u, err := s.UpdateTask(ctx, a.ID, t1.ID, contracts.TaskPatch{Status: &run, StepsDone: &steps})
	if err != nil || u.Status != "running" || u.StepsDone != 3 || !u.FinishedAt.IsZero() {
		t.Fatalf("running = %+v %v", u, err)
	}
	u, err = s.UpdateTask(ctx, a.ID, t1.ID, contracts.TaskPatch{Status: &done, FinishedAt: &fin})
	if err != nil || u.Status != "done" || u.FinishedAt.IsZero() {
		t.Fatalf("done = %+v %v", u, err)
	}
	// Terminal is final.
	if _, err := s.UpdateTask(ctx, a.ID, t1.ID, contracts.TaskPatch{Status: &run}); !errors.Is(err, contracts.ErrInvalidTransition) {
		t.Errorf("terminal->running err = %v", err)
	}
	// Terminal keeps bookkeeping on non-status patches.
	s2 := 99
	if u, err := s.UpdateTask(ctx, a.ID, t1.ID, contracts.TaskPatch{StepsDone: &s2}); err != nil || u.StepsDone != 3 {
		t.Errorf("terminal patch = %+v %v", u, err)
	}
	if _, err := s.UpdateTask(ctx, b.ID, t2.ID, contracts.TaskPatch{Status: &run}); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant UpdateTask err = %v", err)
	}
	if l, _ := s.ListTasks(ctx, a.ID, contracts.TaskDone); len(l) != 1 || l[0].ID != t1.ID {
		t.Errorf("status filter = %+v", l)
	}
}

func TestPG_SchedulesAndRules(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@x.io"), mkUser(t, s, "b@x.io")
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n", Status: "online"})

	next := time.Now().Add(time.Hour).Truncate(time.Second)
	err := s.ReplaceSchedules(ctx, a.ID, n.ID, []contracts.Schedule{
		{ID: "s1", Name: "daily", Cron: "0 9 * * *", Enabled: true, NextRun: next, LastStatus: "ok"},
		{ID: "s2", Name: "weekly", Cron: "0 9 * * 1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceSchedules(ctx, b.ID, n.ID, nil); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant replace err = %v", err)
	}
	l, _ := s.ListSchedules(ctx, a.ID)
	if len(l) != 2 || l[0].ID != "s1" || !l[0].Enabled || !l[0].NextRun.Equal(next) || !l[1].NextRun.IsZero() || l[0].UserID != a.ID || l[0].NodeID != n.ID {
		t.Errorf("schedules = %+v", l)
	}
	if bl, _ := s.ListSchedules(ctx, b.ID); len(bl) != 0 {
		t.Errorf("tenant leak: %+v", bl)
	}
	if err := s.SetScheduleEnabled(ctx, a.ID, "s2", true); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetSchedule(ctx, a.ID, "s2"); !g.Enabled {
		t.Error("enable did not stick")
	}
	if err := s.SetScheduleEnabled(ctx, b.ID, "s2", false); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant enable err = %v", err)
	}
	if _, err := s.GetSchedule(ctx, b.ID, "s1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-tenant GetSchedule err = %v", err)
	}
	// Replace swaps the whole list.
	if err := s.ReplaceSchedules(ctx, a.ID, n.ID, []contracts.Schedule{{ID: "s3", Name: "x"}}); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.ListSchedules(ctx, a.ID); len(l) != 1 || l[0].ID != "s3" {
		t.Errorf("after replace = %+v", l)
	}

	if r, err := s.GetRules(ctx, a.ID); err != nil || r == nil || len(r) != 0 {
		t.Errorf("fresh rules = %#v %v", r, err)
	}
	rules := []contracts.Rule{{ID: "r2", Action: "pay", Mode: "ask"}, {ID: "r1", Action: "read", Mode: "auto"}}
	if err := s.SaveRules(ctx, a.ID, rules); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRules(ctx, a.ID, rules); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetRules(ctx, a.ID)
	if len(got) != 2 || got[0] != rules[0] || got[1] != rules[1] {
		t.Errorf("rules order lost: %+v", got)
	}
	if got, _ := s.GetRules(ctx, b.ID); len(got) != 0 {
		t.Errorf("rules leak: %+v", got)
	}
}

func TestPG_AuditAndMigrationsIdempotent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "a@x.io")
	if err := s.LogAudit(ctx, AuditEntry{UserID: u.ID, Actor: "user", Action: "secret.create", Target: "s1", Meta: json.RawMessage(`{"k":"v"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.LogAudit(ctx, AuditEntry{Action: "login.fail", IP: "1.2.3.4"}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&n); err != nil || n != 2 {
		t.Errorf("audit rows = %d %v", n, err)
	}
	// Running the migrations again is a no-op.
	if err := migrateUp(ctx, s.pool); err != nil {
		t.Errorf("second migrateUp: %v", err)
	}
	// pgvector index really is HNSW with the requested parameters.
	if !s.hasVector {
		return
	}
	var def string
	if err := s.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'memory_chunks_embedding_hnsw_idx' AND schemaname = current_schema()`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "hnsw") || !strings.Contains(def, "m='16'") || !strings.Contains(def, "ef_construction='64'") {
		t.Errorf("hnsw index def = %s", def)
	}
}

func getenvTest() string { return os.Getenv("SYNUS_TEST_DATABASE_URL") }

func TestPG_MessagesMarkRead(t *testing.T) {
	s := newTestStore(t) // skips unless SYNUS_TEST_DATABASE_URL is set
	ctx := context.Background()
	a, b := mkUser(t, s, "ra@x.io"), mkUser(t, s, "rb@x.io")
	if _, err := s.CreateThread(ctx, a.ID, contracts.Thread{ID: "t1", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []contracts.Message{
		{ID: "u-a", ThreadID: "t1", Role: "user", Content: "a", TaskID: "k1"},
		{ID: "u-b", ThreadID: "t1", Role: "user", Content: "b", TaskID: "k2"},
		{ID: "a-1", ThreadID: "t1", Role: "assistant", Content: "c", TaskID: "k1"},
	} {
		if err := s.SaveMessage(ctx, a.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(1794487300, 0)
	got, err := s.MarkMessagesRead(ctx, a.ID, "t1", "k1", []string{"u-a", "u-b", "a-1", "nope"}, at)
	if err != nil || len(got) != 1 || got[0] != "u-a" {
		t.Fatalf("marked = %v, %v", got, err)
	}
	if again, _ := s.MarkMessagesRead(ctx, a.ID, "t1", "k1", []string{"u-a"}, at); len(again) != 0 {
		t.Fatalf("re-marked: %v", again)
	}
	if other, _ := s.MarkMessagesRead(ctx, b.ID, "t1", "k2", []string{"u-b"}, at); len(other) != 0 {
		t.Fatalf("other user marked: %v", other)
	}
	msgs, _ := s.ListMessages(ctx, a.ID, "t1")
	for _, m := range msgs {
		if (m.ID == "u-a") != (m.ReadAt != nil) {
			t.Fatalf("%s read_at = %v", m.ID, m.ReadAt)
		}
	}
	if msgs[0].ReadAt != nil && msgs[0].ReadAt.Unix() != at.Unix() {
		t.Fatalf("read_at = %v", msgs[0].ReadAt)
	}
}
