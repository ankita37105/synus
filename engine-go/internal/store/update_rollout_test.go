package store

import (
	"context"
	"testing"
)

func TestUpdateRolloutRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if got, err := s.GetUpdateRollout(ctx); err != nil || got != "" {
		t.Fatalf("empty: %q %v", got, err)
	}
	for _, v := range []string{`{"a":1}`, `{"a":2}`} {
		if err := s.SaveUpdateRollout(ctx, v); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.GetUpdateRollout(ctx); got != v {
			t.Fatalf("got %q want %q", got, v)
		}
	}
}
