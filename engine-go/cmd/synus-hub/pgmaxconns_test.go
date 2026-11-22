package main

import "testing"

func TestParsePGMaxConns(t *testing.T) {
	cases := map[string]int32{"": 32, "abc": 32, " 64 ": 64, "1": 4, "-5": 4, "4": 4, "256": 256, "9999": 256, "99999999999999999999": 32}
	for in, want := range cases {
		if got := parsePGMaxConns(in); got != want {
			t.Errorf("parsePGMaxConns(%q) = %d, want %d", in, got, want)
		}
	}
}
