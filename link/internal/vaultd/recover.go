package vaultd

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/nacl/box"
)

// Server recovery (PVAULT-NODE 6). Everything runs on this node's own clock and PIN state.
const (
	recoveryDelay   = 24 * time.Hour
	recoveryAttempt = 5
	pinMinDigits    = 10
)

// argon2id parameters from the spec: 64 MiB, 3 passes. Tests lower them via pinMem.
var pinMem uint32 = 64 * 1024

func hashPIN(pin string, salt []byte) []byte {
	return argon2.IDKey([]byte(pin), salt, 3, pinMem, 1, 32)
}

func pinStrongEnough(pin string) bool {
	if len(pin) < pinMinDigits {
		return false
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (d *Daemon) queueRecoverResult(res map[string]any) {
	_, _ = d.S.queueOut("pv.recover_result", res)
}

func opPVRecover(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Action        string `json:"action"`
		RecoveryID    string `json:"recovery_id"`
		SealedRequest string `json:"sealed_request"`
		NodeWrap      string `json:"node_wrap"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	d.S.mu.Lock()
	defer d.S.mu.Unlock()
	r, _, err := d.currentRoster()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errf("roster_required", "no roster has been accepted yet")
	}
	st, err := d.S.loadRecovery()
	if err != nil {
		return nil, errf("storage_error", "recovery state unreadable")
	}
	save := func() error {
		if err := d.S.saveRecovery(st); err != nil {
			return errf("storage_error", "could not store recovery state")
		}
		return nil
	}
	openReq := func(v any) error {
		sealed, err := dec(a.SealedRequest)
		if err != nil {
			return errf("bad_request", "sealed_request is invalid")
		}
		pt, err := d.S.kp.Open(sealed)
		if err != nil {
			return errf("ct_open_failed", "request could not be opened")
		}
		defer zero(pt)
		if json.Unmarshal(pt, v) != nil {
			return errf("bad_request", "request is not valid JSON")
		}
		return nil
	}
	switch a.Action {
	case "set_pin":
		var req struct {
			PIN string `json:"pin"`
		}
		if err := openReq(&req); err != nil {
			return nil, err
		}
		if !pinStrongEnough(req.PIN) {
			d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "failed", "code": "pin_weak"})
			return map[string]any{"status": "failed", "code": "pin_weak"}, nil
		}
		salt := randBytes(16)
		st.PinSalt, st.PinHash, st.AttemptsLeft = enc(salt), enc(hashPIN(req.PIN, salt)), recoveryAttempt
		if err := save(); err != nil {
			return nil, err
		}
		d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "ready"})
		return map[string]any{"status": "ready"}, nil

	case "start":
		var req struct {
			PIN        string `json:"pin"`
			EphPub     string `json:"eph_pub"`
			DeviceSPKI string `json:"device_spki"`
			RecoveryID string `json:"recovery_id"`
		}
		if !validID(a.RecoveryID) {
			return nil, errf("bad_request", "recovery_id is invalid")
		}
		if err := openReq(&req); err != nil {
			return nil, err
		}
		if req.RecoveryID != a.RecoveryID {
			return nil, errf("bad_request", "request does not match recovery_id")
		}
		if st.PinHash == "" {
			return nil, errf("bad_request", "no recovery PIN is set")
		}
		if st.AttemptsLeft <= 0 {
			d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "failed", "code": "locked"})
			return map[string]any{"status": "failed", "code": "locked"}, nil
		}
		salt, e1 := dec(st.PinSalt)
		want, e2 := dec(st.PinHash)
		if e1 != nil || e2 != nil {
			return nil, errf("storage_error", "recovery state is corrupt")
		}
		if subtle.ConstantTimeCompare(hashPIN(req.PIN, salt), want) != 1 {
			st.AttemptsLeft--
			if err := save(); err != nil {
				return nil, err
			}
			code := "pin_wrong"
			if st.AttemptsLeft <= 0 {
				code = "locked"
			}
			d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "failed", "code": code, "attempts_left": st.AttemptsLeft})
			return map[string]any{"status": "failed", "code": code, "attempts_left": st.AttemptsLeft}, nil
		}
		if ep, err := dec(req.EphPub); err != nil || len(ep) != 32 || a.NodeWrap == "" {
			return nil, errf("bad_request", "eph_pub or node_wrap is invalid")
		}
		st.AttemptsLeft = recoveryAttempt
		ready := d.now().Add(recoveryDelay).Unix()
		st.Requests[a.RecoveryID] = &recoveryReq{EphPub: req.EphPub, SPKI: req.DeviceSPKI, ReadyAt: ready, NodeWrap: a.NodeWrap}
		if err := save(); err != nil {
			return nil, err
		}
		res := map[string]any{"recovery_id": a.RecoveryID, "status": "pending", "ready_at": ready, "attempts_left": st.AttemptsLeft}
		d.queueRecoverResult(res)
		return res, nil

	case "poll":
		rq := st.Requests[a.RecoveryID]
		if rq == nil {
			d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "failed", "code": "unknown"})
			return map[string]any{"status": "failed", "code": "unknown"}, nil
		}
		if d.now().Unix() < rq.ReadyAt {
			res := map[string]any{"recovery_id": a.RecoveryID, "status": "pending", "ready_at": rq.ReadyAt}
			d.queueRecoverResult(res)
			return res, nil
		}
		uvk, err := d.openNodeWrap(rq)
		if err != nil {
			delete(st.Requests, a.RecoveryID)
			_ = save()
			d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "failed", "code": "wrap_invalid"})
			return map[string]any{"status": "failed", "code": "wrap_invalid"}, nil
		}
		defer zero(uvk)
		ep, _ := dec(rq.EphPub)
		var pub [32]byte
		copy(pub[:], ep)
		sealed, err := box.SealAnonymous(nil, uvk, &pub, rand.Reader)
		if err != nil {
			return nil, errf("internal", "seal failed")
		}
		delete(st.Requests, a.RecoveryID) // the request is forgotten once answered
		if err := save(); err != nil {
			return nil, err
		}
		res := map[string]any{"recovery_id": a.RecoveryID, "status": "ready", "sealed_uvk": enc(sealed)}
		d.queueRecoverResult(res)
		return res, nil

	case "cancel":
		delete(st.Requests, a.RecoveryID)
		if err := save(); err != nil {
			return nil, err
		}
		d.queueRecoverResult(map[string]any{"recovery_id": a.RecoveryID, "status": "cancelled"})
		return map[string]any{"status": "cancelled"}, nil
	}
	return nil, errf("bad_request", "unknown recovery action")
}

// openNodeWrap opens the stored kind:"node" keywrap (crypto_box_seal of the UVK).
func (d *Daemon) openNodeWrap(rq *recoveryReq) ([]byte, error) {
	w, err := dec(strings.TrimSpace(rq.NodeWrap))
	if err != nil {
		return nil, err
	}
	uvk, err := d.S.kp.Open(w)
	if err != nil || len(uvk) != 32 {
		zero(uvk)
		return nil, errors.New("node wrap could not be opened")
	}
	return uvk, nil
}
