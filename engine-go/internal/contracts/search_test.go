package contracts

import (
	"reflect"
	"testing"
)

func TestEscapeLike(t *testing.T) {
	for in, want := range map[string]string{
		`\`:       `\\`,
		`a\_`:     `a\\\_`,
		`100%`:    `100\%`,
		`a_b%c\d`: `a\_b\%c\\d`,
		`plain`:   `plain`,
	} {
		if got := EscapeLike(in); got != want {
			t.Errorf("EscapeLike(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchTerms_DropsShort(t *testing.T) {
	if got := SearchTerms("a b _ %"); len(got) != 0 {
		t.Fatalf("short terms kept: %v", got)
	}
	if got := SearchTerms("a deploy x ab"); !reflect.DeepEqual(got, []string{"deploy", "ab"}) {
		t.Fatalf("terms = %v", got)
	}
}
