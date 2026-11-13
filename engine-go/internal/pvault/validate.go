package pvault

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/synus/hub/internal/contracts"
)

// Item types (PVAULT-API 3).
var itemTypes = map[string]bool{"env": true, "login": true, "note": true, "session": true, "connector_dek": true}

// ValidItemType reports whether t is a known item type.
func ValidItemType(t string) bool { return itemTypes[t] }

// blobMin is the minimum pv1 blob: 1 + 24 + 16.
const blobMin = 41

// CheckBlob verifies the only things the hub can know about a pv1 blob: it is
// strict base64, long enough and starts with version byte 0x01.
func CheckBlob(raw []byte) error {
	if len(raw) < blobMin {
		return errors.New("blob too short")
	}
	if raw[0] != 0x01 {
		return errors.New("unknown blob version")
	}
	return nil
}

// ItemInput is a decoded item write body.
type ItemInput struct {
	Type      string
	CT        []byte
	WrappedIK string
	BlindSite string
	Sites     []string
}

// CheckItem validates sizes, base64 and the blob header of an item write.
func CheckItem(typ, ctB64, wrappedIKB64, blindSite string, sites []string) (ItemInput, error) {
	if !ValidItemType(typ) {
		return ItemInput{}, errors.New("unknown item type")
	}
	ct, err := DecodeB64(ctB64)
	if err != nil {
		return ItemInput{}, errors.New("ct is not URL-safe base64")
	}
	max := contracts.PVMaxCT
	if typ == "session" {
		max = contracts.PVMaxCTSession
	}
	if len(ct) > max {
		return ItemInput{}, errors.New("ct too large")
	}
	if err := CheckBlob(ct); err != nil {
		return ItemInput{}, fmt.Errorf("ct: %w", err)
	}
	ik, err := DecodeB64(wrappedIKB64)
	if err != nil || len(ik) != contracts.PVWrappedIKBytes {
		return ItemInput{}, errors.New("wrapped_ik must be 73 bytes")
	}
	if err := CheckBlob(ik); err != nil {
		return ItemInput{}, fmt.Errorf("wrapped_ik: %w", err)
	}
	if blindSite != "" {
		if _, err := DecodeB64Len(blindSite, 32); err != nil {
			return ItemInput{}, errors.New("blind_site must be 32 bytes")
		}
	}
	if len(sites) > 64 {
		return ItemInput{}, errors.New("too many sites")
	}
	for _, s := range sites {
		if _, err := DecodeB64Len(s, 32); err != nil {
			return ItemInput{}, errors.New("sites entries must be 32 bytes")
		}
	}
	return ItemInput{Type: typ, CT: ct, WrappedIK: wrappedIKB64, BlindSite: blindSite, Sites: sites}, nil
}

// Wrap sizes: a pv1 blob of a 32-byte UVK is 1+24+32+16 = 73 bytes; a
// crypto_box_seal of 32 bytes is 32+16+32 = 80 bytes.
const (
	WrappedUVKBlob = 73
	WrappedUVKSeal = 80
)

// Argon2 floor (PVAULT-CRYPTO 3.1).
const (
	MinMemLimit = 67108864
	MinOpsLimit = 2
)

// CheckKeywrap validates a keywrap's shape and the passphrase KDF floor.
func CheckKeywrap(kind, paramsJSON, wrappedB64 string) error {
	wrapped, err := DecodeB64(wrappedB64)
	if err != nil {
		return errors.New("wrapped_uvk is not URL-safe base64")
	}
	var params map[string]any
	if paramsJSON == "" {
		paramsJSON = "{}"
	}
	dec := json.NewDecoder(bytesReader(paramsJSON))
	dec.UseNumber()
	if err := dec.Decode(&params); err != nil || params == nil {
		return errors.New("params must be a JSON object")
	}
	if len(paramsJSON) > 2048 {
		return errors.New("params too large")
	}
	switch kind {
	case "passphrase":
		if len(wrapped) != WrappedUVKBlob || CheckBlob(wrapped) != nil {
			return errors.New("wrapped_uvk must be a 73-byte pv1 blob")
		}
		if params["alg"] != "argon2id13" {
			return errors.New("params.alg must be argon2id13")
		}
		mem, ok1 := intParam(params["memlimit"])
		ops, ok2 := intParam(params["opslimit"])
		if !ok1 || !ok2 || mem < MinMemLimit || ops < MinOpsLimit {
			return errors.New("passphrase KDF params below the floor")
		}
		salt, _ := params["salt"].(string)
		if _, err := DecodeB64Len(salt, 16); err != nil {
			return errors.New("params.salt must be 16 bytes")
		}
	case "passkey":
		if len(wrapped) != WrappedUVKBlob || CheckBlob(wrapped) != nil {
			return errors.New("wrapped_uvk must be a 73-byte pv1 blob")
		}
		if s, _ := params["cred_id"].(string); s == "" {
			return errors.New("params.cred_id required")
		}
		salt, _ := params["prf_salt"].(string)
		if _, err := DecodeB64Len(salt, 32); err != nil {
			return errors.New("params.prf_salt must be 32 bytes")
		}
	case "recovery":
		if len(wrapped) != WrappedUVKBlob || CheckBlob(wrapped) != nil {
			return errors.New("wrapped_uvk must be a 73-byte pv1 blob")
		}
	case "node":
		if len(wrapped) != WrappedUVKSeal {
			return errors.New("wrapped_uvk must be an 80-byte sealed box")
		}
		if s, _ := params["node_id"].(string); s == "" {
			return errors.New("params.node_id required")
		}
		if s, _ := params["fp"].(string); s == "" {
			return errors.New("params.fp required")
		}
	default:
		return errors.New("unknown keywrap kind")
	}
	return nil
}

func intParam(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}
