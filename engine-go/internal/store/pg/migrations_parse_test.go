package pg

import (
	"io/fs"
	"strings"
	"testing"
)

// TestMigrationsHaveGooseMarkers guards the hub against crash-looping on start:
// goose refuses any migration without "-- +goose Up", and statements containing
// $$ bodies must be wrapped in StatementBegin/StatementEnd.
func TestMigrationsHaveGooseMarkers(t *testing.T) {
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	for _, name := range files {
		b, err := fs.ReadFile(migrationsFS, name)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		up := strings.Index(s, "-- +goose Up")
		if up < 0 {
			t.Errorf("%s: missing \"-- +goose Up\"", name)
			continue
		}
		// Nothing but comments/blank lines may come before the Up marker.
		for _, line := range strings.Split(s[:up], "\n") {
			if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "--") {
				t.Errorf("%s: SQL before \"-- +goose Up\": %q", name, l)
				break
			}
		}
		if strings.Contains(s, "$$") && !strings.Contains(s, "+goose StatementBegin") {
			t.Errorf("%s: $$ body without +goose StatementBegin/StatementEnd", name)
		}
	}
}
