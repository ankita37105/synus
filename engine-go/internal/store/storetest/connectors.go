package storetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
)

// ConnectorStore is what RunConnectors needs: users plus the connector tables.
type ConnectorStore interface {
	contracts.Store
	connectors.Store
}

// RunConnectors runs the connector persistence suite against st.
func RunConnectors(t *testing.T, st ConnectorStore) {
	ctx := context.Background()
	var seq atomic.Int64
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("c-%d-%d@example.com", time.Now().UnixNano(), seq.Add(1)), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	t.Run("ConnectorsCRUDAndIsolation", func(t *testing.T) {
		u1, u2 := user(t), user(t)
		rec := connectors.Record{Connector: connectors.Connector{
			ID: "c1", UserID: u1, Type: "mcp", Label: "Notion", Status: "connected", Account: "mcp.notion.com",
			Scopes: []string{"a", "b"}, MCPURL: "https://mcp.notion.com/mcp", MCPAuth: "bearer", MCPHeader: "", CatalogID: "notion",
			CreatedAt: time.Now().UTC().Truncate(time.Second),
		}, Blob: []byte("blob-1")}
		if err := st.PutConnector(ctx, rec); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetConnector(ctx, u1, "c1")
		if err != nil || got.Label != "Notion" || len(got.Scopes) != 2 || got.MCPURL != rec.MCPURL || got.CatalogID != "notion" ||
			!bytes.Equal(got.Blob, []byte("blob-1")) || !got.CreatedAt.Equal(rec.CreatedAt) {
			t.Fatalf("get: %+v %v", got, err)
		}
		// Upsert keeps created_at and replaces the rest.
		rec.Status, rec.Blob, rec.CreatedAt = "expired", []byte("blob-2"), time.Time{}
		if err := st.PutConnector(ctx, rec); err != nil {
			t.Fatal(err)
		}
		got, _ = st.GetConnector(ctx, u1, "c1")
		if got.Status != "expired" || string(got.Blob) != "blob-2" || got.CreatedAt.IsZero() {
			t.Fatalf("upsert: %+v", got)
		}
		// Tenant isolation: same id for another user is a different row.
		if _, err := st.GetConnector(ctx, u2, "c1"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatalf("u2 get: %v", err)
		}
		if l, _ := st.ListConnectors(ctx, u2); len(l) != 0 {
			t.Fatal("u2 list leaks")
		}
		if err := st.DeleteConnector(ctx, u2, "c1"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatalf("u2 delete: %v", err)
		}
		if l, _ := st.ListConnectors(ctx, u1); len(l) != 1 {
			t.Fatalf("list: %+v", l)
		}
		if err := st.DeleteConnector(ctx, u1, "c1"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteConnector(ctx, u1, "c1"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatalf("double delete: %v", err)
		}
	})
	t.Run("PendingSingleUseAndExpiry", func(t *testing.T) {
		u := user(t)
		now := time.Now().UTC().Truncate(time.Second)
		key := fmt.Sprintf("k-%d", now.UnixNano())
		if err := st.PutPending(ctx, connectors.Pending{Key: key, UserID: u, Blob: []byte("p"), ExpiresAt: now.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
		p, err := st.TakePending(ctx, key, now)
		if err != nil || p.UserID != u || string(p.Blob) != "p" {
			t.Fatalf("take: %+v %v", p, err)
		}
		if _, err := st.TakePending(ctx, key, now); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatalf("second take: %v", err)
		}
		_ = st.PutPending(ctx, connectors.Pending{Key: key + "x", UserID: u, Blob: []byte("p"), ExpiresAt: now.Add(-time.Second)})
		if _, err := st.TakePending(ctx, key+"x", now); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatalf("expired take: %v", err)
		}
	})
	t.Run("ClientsAndAudit", func(t *testing.T) {
		u1, u2 := user(t), user(t)
		if _, err := st.GetClient(ctx, u1, "https://as"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatal(err)
		}
		if err := st.PutClient(ctx, u1, "https://as", []byte("c1")); err != nil {
			t.Fatal(err)
		}
		if err := st.PutClient(ctx, u1, "https://as", []byte("c2")); err != nil {
			t.Fatal(err)
		}
		if b, err := st.GetClient(ctx, u1, "https://as"); err != nil || string(b) != "c2" {
			t.Fatalf("%q %v", b, err)
		}
		if _, err := st.GetClient(ctx, u2, "https://as"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatal("client leaks across users")
		}
		if err := st.AddAudit(ctx, connectors.AuditEntry{UserID: u1, ConnectorID: "c", Tool: "gmail_send", TaskID: "t", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("DeleteUserPurgesConnectors", func(t *testing.T) {
		d, ok := st.(interface {
			DeleteUserData(ctx context.Context, userID string) error
		})
		if !ok {
			t.Skip("no DeleteUserData")
		}
		u := user(t)
		_ = st.PutConnector(ctx, connectors.Record{Connector: connectors.Connector{ID: "z", UserID: u, Type: "github", Label: "g", Status: "connected"}, Blob: []byte("b")})
		_ = st.PutClient(ctx, u, "s", []byte("c"))
		_ = st.PutPending(ctx, connectors.Pending{Key: "pk-" + u, UserID: u, Blob: []byte("p"), ExpiresAt: time.Now().Add(time.Hour)})
		_ = st.AddAudit(ctx, connectors.AuditEntry{UserID: u, ConnectorID: "z", Tool: "t"})
		if err := d.DeleteUserData(ctx, u); err != nil {
			t.Fatalf("DeleteUserData: %v", err)
		}
		if l, _ := st.ListConnectors(ctx, u); len(l) != 0 {
			t.Fatal("connectors survived account deletion")
		}
		if _, err := st.GetClient(ctx, u, "s"); !errors.Is(err, connectors.ErrNotFound) {
			t.Fatal("client survived account deletion")
		}
	})
}
