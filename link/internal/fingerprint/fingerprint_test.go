package fingerprint

import (
	"regexp"
	"testing"
)

func TestFormat(t *testing.T) {
	fp := Of(make([]byte, 32))
	if !regexp.MustCompile(`^([A-Z2-7]{4}-){7}[A-Z2-7]{4}$`).MatchString(fp) {
		t.Fatalf("bad format %q", fp)
	}
	// SHA-256 of 32 zero bytes starts 66687aadf862bd776c8fc18b8e9f8e20089714856ee233b3902a591d0d5f2925.
	if fp != "MZUH-VLPY-MK6X-O3EP-YGFY-5H4O-EAEJ-OFEF" {
		t.Fatalf("unexpected fingerprint %q", fp)
	}
}
