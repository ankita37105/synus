package pvault

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func pvBlob(n int) string {
	b := bytes.Repeat([]byte{7}, n)
	b[0] = 0x01
	return base64.RawURLEncoding.EncodeToString(b)
}

// connector_dek items are ordinary opaque items to the hub: same blob shape, the 64 KiB cap (not the session cap).
func TestCheckItemConnectorDek(t *testing.T) {
	if !ValidItemType("connector_dek") {
		t.Fatal("connector_dek must be a valid item type")
	}
	// a padded 256 byte plaintext seals to 1+24+256+16 bytes
	in, err := CheckItem("connector_dek", pvBlob(1+24+256+16), pvBlob(73), "", nil)
	if err != nil {
		t.Fatalf("valid connector_dek rejected: %v", err)
	}
	if in.Type != "connector_dek" || len(in.CT) != 1+24+256+16 {
		t.Fatalf("unexpected decode: %+v", in)
	}
	if _, err := CheckItem("connector_dek", pvBlob(64<<10+1), pvBlob(73), "", nil); err == nil {
		t.Fatal("oversize connector_dek ct accepted (session cap must not apply)")
	}
	if _, err := CheckItem("connector_dek", pvBlob(41), pvBlob(72), "", nil); err == nil {
		t.Fatal("short wrapped_ik accepted")
	}
	if _, err := CheckItem("connector_key", pvBlob(41), pvBlob(73), "", nil); err == nil {
		t.Fatal("unknown type accepted")
	}
	// the hub never sees connector ids or origins: no blind site is expected for this type, and one must still be 32 bytes if sent
	if _, err := CheckItem("connector_dek", pvBlob(41), pvBlob(73), "AAAA", nil); err == nil {
		t.Fatal("short blind_site accepted")
	}
}
