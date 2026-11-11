package httpapi

import (
	"encoding/base64"
	"net/http"
	"os"
	"strings"
)

// relaySignature forwards the release manifest and its Ed25519 signature, read
// from <file>.manifest.json and <file>.sig next to the artifact. The hub never
// signs anything and does not interpret either file; nodes verify them against
// the release key they pinned at install time. Missing files simply omit the
// headers (nodes reject unsigned artifacts).
func relaySignature(w http.ResponseWriter, artifact string) {
	if b, err := os.ReadFile(artifact + ".manifest.json"); err == nil && len(b) > 0 && len(b) <= 16<<10 {
		w.Header().Set("X-Synus-Manifest", base64.StdEncoding.EncodeToString(b))
	}
	if b, err := os.ReadFile(artifact + ".sig"); err == nil && len(b) > 0 && len(b) <= 4<<10 {
		t := strings.TrimSpace(string(b))
		if _, derr := base64.StdEncoding.DecodeString(t); derr == nil && t != "" {
			w.Header().Set("X-Synus-Signature", t) // file already holds base64
		} else {
			w.Header().Set("X-Synus-Signature", base64.StdEncoding.EncodeToString(b))
		}
	}
}
