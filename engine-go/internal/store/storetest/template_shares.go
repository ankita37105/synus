package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// templateShares covers the email-keyed Team allow-list: pending shares for
// emails without an account, read-time binding to the account, the atomic
// SetTemplateShares and owner scoping.
func templateShares(t *testing.T, st TemplatesStore, owner, stranger string) {
	ctx := context.Background()
	ss, ok := st.(contracts.TemplateShareStore)
	if !ok {
		t.Skip("no TemplateShareStore")
	}
	femail := fmt.Sprintf("friend-%d@example.com", time.Now().UnixNano())
	other := "someone-else@example.com"
	f, err := st.CreateUser(ctx, femail, "F", "hash")
	if err != nil {
		t.Fatal(err)
	}
	friend := f.ID
	tp, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: owner, Name: "Team", Manifest: []byte(`{"format":"synus.bot/v1"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := ss.AddTemplateShare(ctx, stranger, tp.ID, femail); !isNotFound(err) {
		t.Fatalf("non-owner share err = %v", err)
	}
	for i := 0; i < 2; i++ { // idempotent
		if err := ss.AddTemplateShare(ctx, owner, tp.ID, femail); err != nil {
			t.Fatal(err)
		}
	}
	// An email with no account is stored as pending, indistinguishable in the list.
	if err := ss.AddTemplateShare(ctx, owner, tp.ID, other); err != nil {
		t.Fatal(err)
	}
	if l, err := ss.ListTemplateShares(ctx, owner, tp.ID); err != nil || len(l) != 2 {
		t.Fatalf("shares = %+v %v", l, err)
	}
	if _, err := ss.ListTemplateShares(ctx, stranger, tp.ID); !isNotFound(err) {
		t.Fatalf("non-owner list err = %v", err)
	}
	// Signup does not verify the login email: an account holding the email
	// without a VERIFIED security email gets nothing, a pending one neither.
	if l, err := ss.ListTemplatesSharedWith(ctx, friend); err != nil || len(l) != 0 {
		t.Fatalf("unverified shared with = %+v %v", l, err)
	}
	if _, err := ss.SharedTemplateFor(ctx, friend, tp.ID); !isNotFound(err) {
		t.Fatalf("unverified access err = %v", err)
	}
	if ap, ok := st.(contracts.AccountSecProvider); ok {
		as, err := ap.AccountSec(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := as.ASSetPendingEmail(ctx, friend, femail, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
		if _, err := ss.SharedTemplateFor(ctx, friend, tp.ID); !isNotFound(err) {
			t.Fatalf("pending-email access err = %v", err)
		}
		if _, err := as.ASVerifyEmail(ctx, friend, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Skip("no AccountSecProvider")
	}
	if l, err := ss.ListTemplatesSharedWith(ctx, friend); err != nil || len(l) != 1 || l[0].Template.ID != tp.ID || l[0].OwnerID != owner {
		t.Fatalf("shared with = %+v %v", l, err)
	}
	if l, err := ss.ListTemplatesSharedWith(ctx, stranger); err != nil || len(l) != 0 {
		t.Fatalf("stranger list = %+v %v", l, err)
	}
	if _, err := ss.SharedTemplateFor(ctx, stranger, tp.ID); !isNotFound(err) {
		t.Fatalf("stranger access err = %v", err)
	}
	if got, err := ss.SharedTemplateFor(ctx, friend, tp.ID); err != nil || got.Template.Name != "Team" {
		t.Fatalf("friend access = %+v %v", got, err)
	}
	if err := ss.RemoveTemplateShare(ctx, stranger, tp.ID, femail); !isNotFound(err) {
		t.Fatalf("non-owner remove err = %v", err)
	}
	if err := ss.RemoveTemplateShare(ctx, owner, tp.ID, femail); err != nil {
		t.Fatal(err)
	}
	if err := ss.RemoveTemplateShare(ctx, owner, tp.ID, femail); !isNotFound(err) {
		t.Fatalf("double remove err = %v", err)
	}
	if _, err := ss.SharedTemplateFor(ctx, friend, tp.ID); !isNotFound(err) {
		t.Fatalf("after revoke err = %v", err)
	}
	// SetTemplateShares replaces the list atomically; non-owners are refused.
	if err := ss.SetTemplateShares(ctx, stranger, tp.ID, []string{femail}); !isNotFound(err) {
		t.Fatalf("non-owner set err = %v", err)
	}
	if err := ss.SetTemplateShares(ctx, owner, tp.ID, []string{femail, "third@example.com"}); err != nil {
		t.Fatal(err)
	}
	if l, err := ss.ListTemplateShares(ctx, owner, tp.ID); err != nil || len(l) != 2 {
		t.Fatalf("after set = %+v %v", l, err)
	}
	if _, err := ss.SharedTemplateFor(ctx, friend, tp.ID); err != nil {
		t.Fatalf("friend after set err = %v", err)
	}
	if err := ss.SetTemplateShares(ctx, owner, tp.ID, []string{"third@example.com"}); err != nil {
		t.Fatal(err)
	}
	if l, err := ss.ListTemplateShares(ctx, owner, tp.ID); err != nil || len(l) != 1 || l[0].Email != "third@example.com" {
		t.Fatalf("after shrink = %+v %v", l, err)
	}
	if _, err := ss.SharedTemplateFor(ctx, friend, tp.ID); !isNotFound(err) {
		t.Fatalf("friend after shrink err = %v", err)
	}
	if err := ss.SetTemplateShares(ctx, owner, tp.ID, nil); err != nil {
		t.Fatal(err)
	}
	if l, _ := ss.ListTemplateShares(ctx, owner, tp.ID); len(l) != 0 {
		t.Fatalf("after clear = %+v", l)
	}
	// An owner who shares with their own email never sees it as "shared with me".
	oe, err := st.UserByID(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := ss.AddTemplateShare(ctx, owner, tp.ID, oe.Email); err != nil {
		t.Fatal(err)
	}
	if l, err := ss.ListTemplatesSharedWith(ctx, owner); err != nil || len(l) != 0 {
		t.Fatalf("owner shared list = %+v %v", l, err)
	}
	// Deleting the template drops its shares.
	_ = ss.AddTemplateShare(ctx, owner, tp.ID, femail)
	if err := st.DeleteTemplate(ctx, owner, tp.ID); err != nil {
		t.Fatal(err)
	}
	if l, err := ss.ListTemplatesSharedWith(ctx, friend); err != nil || len(l) != 0 {
		t.Fatalf("after delete = %+v %v", l, err)
	}
}
