package vaultd

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/synus/link/internal/fingerprint"
)

// Roster is the browser-signed list of the user's servers (PVAULT-CRYPTO 6).
type Roster struct {
	V        int          `json:"v"`
	InboxPub string       `json:"inbox_pub"`
	Nodes    []RosterNode `json:"nodes"`
	TS       int64        `json:"ts"`
	UserID   string       `json:"user_id"`
}

// RosterNode is one server of the roster; PubB64 is the VAULT X25519 key (not the link key).
type RosterNode struct {
	FP     string `json:"fp"`
	ID     string `json:"id"`
	PubB64 string `json:"pub_b64"`
}

const rosterPrefix = "pv1|roster|"

// ParseRoster verifies sig over "pv1|roster|" || canon with signPub and returns the parsed
// roster. The exact canonical string is verified, never re-serialised; it must also BE
// canonical (sorted keys at every level, no whitespace, integers only, minimal escapes), so a
// signed but non-canonical document is refused.
func ParseRoster(canon, sigB64, signPubB64 string) (*Roster, error) {
	pub, err := dec(signPubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errf("roster_invalid", "bad signing key")
	}
	sig, err := dec(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errf("roster_invalid", "bad signature encoding")
	}
	msg := append([]byte(rosterPrefix), canon...)
	if !ed25519.Verify(pub, msg, sig) {
		return nil, errf("roster_invalid", "signature does not verify")
	}
	re, err := canonicalize([]byte(canon))
	if err != nil || re != canon {
		return nil, errf("roster_invalid", "roster is not canonical")
	}
	var r Roster
	d := json.NewDecoder(bytes.NewReader([]byte(canon)))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil || r.V != 1 || r.UserID == "" || r.TS <= 0 {
		return nil, errf("roster_invalid", "roster fields are invalid")
	}
	ip, err := dec(r.InboxPub)
	if err != nil || len(ip) != 32 {
		return nil, errf("roster_invalid", "bad inbox_pub")
	}
	if !sort.SliceIsSorted(r.Nodes, func(i, j int) bool { return r.Nodes[i].ID < r.Nodes[j].ID }) {
		return nil, errf("roster_invalid", "nodes are not sorted by id")
	}
	seen := map[string]bool{}
	for _, n := range r.Nodes {
		raw, err := dec(n.PubB64)
		if err != nil || len(raw) != 32 || n.ID == "" || seen[n.ID] {
			return nil, errf("roster_invalid", "bad node entry")
		}
		seen[n.ID] = true
		if n.FP != fingerprint.Of(raw) {
			return nil, errf("roster_invalid", "node fingerprint does not match its key")
		}
	}
	return &r, nil
}

// canonicalize re-serialises JSON in the roster canonical form: keys sorted bytewise at every
// level, no whitespace, integers only (floats are rejected), minimal RFC 8259 escapes.
func canonicalize(raw []byte) (string, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return "", err
	}
	if d.More() {
		return "", errors.New("trailing data")
	}
	var b bytes.Buffer
	if err := writeCanon(&b, v); err != nil {
		return "", err
	}
	return b.String(), nil
}

func writeCanon(b *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case json.Number:
		if _, err := strconv.ParseInt(string(t), 10, 64); err != nil {
			return errors.New("non-integer number")
		}
		b.WriteString(string(t))
	case string:
		writeCanonString(b, t)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanon(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys) // Go compares strings bytewise (UTF-8 order)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonString(b, k)
			b.WriteByte(':')
			if err := writeCanon(b, t[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return errors.New("unsupported value")
	}
	return nil
}

func writeCanonString(b *bytes.Buffer, s string) {
	const hexd = "0123456789abcdef"
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexd[r>>4])
			b.WriteByte(hexd[r&0xf])
		case r == utf8.RuneError:
			b.WriteString("�")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}

// ---- recovery state (phase 7) ----

type recoveryState struct {
	PinHash      string                  `json:"pin_hash,omitempty"`
	PinSalt      string                  `json:"pin_salt,omitempty"`
	AttemptsLeft int                     `json:"attempts_left"`
	Requests     map[string]*recoveryReq `json:"requests"`
	// Seen remembers accepted signed set_pin/start frames ("action|recovery_id" -> ts) to refuse replays.
	Seen map[string]int64 `json:"seen,omitempty"`
}

type recoveryReq struct {
	EphPub   string `json:"eph_pub"`
	SPKI     string `json:"device_spki"`
	ReadyAt  int64  `json:"ready_at"`
	NodeWrap string `json:"node_wrap"`
}
