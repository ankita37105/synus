package keyd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/synus/hub/internal/connectors"
)

// Custody is the hub-side adapter over a Caller. It implements
// connectors.Custody (and hubkeys.Crypter, which has the same Wrap/Unwrap
// shape) and carries the admin / lease / private-mode calls the HTTP layer
// needs. The hub process holds no key: every method is one keyd round trip.
type Custody struct{ C Caller }

var _ connectors.Custody = (*Custody)(nil)

// NewCustody wraps a Caller (a *Client, or LocalCaller in tests).
func NewCustody(c Caller) *Custody { return &Custody{C: c} }

// Wrap implements connectors.Sealer.
func (k *Custody) Wrap(ctx context.Context, userID, purpose, objectID string, pt, prev []byte) ([]byte, error) {
	var res WrapResult
	if err := k.C.Call(ctx, OpWrap, userID, WrapArgs{Purpose: purpose, ObjectID: objectID, Plaintext: pt, Prev: prev}, &res); err != nil {
		return nil, mapErr(err)
	}
	return res.Blob, nil
}

// Unwrap implements connectors.Sealer.
func (k *Custody) Unwrap(ctx context.Context, userID, purpose, objectID string, blob []byte) ([]byte, []byte, error) {
	var res UnwrapResult
	if err := k.C.Call(ctx, OpUnwrap, userID, UnwrapArgs{Purpose: purpose, ObjectID: objectID, Blob: blob}, &res); err != nil {
		return nil, nil, mapErr(err)
	}
	var up []byte
	if res.Upgrade != nil {
		up = res.Upgrade.Blob
	}
	return res.Plaintext, up, nil
}

// Token implements connectors.Custody.
func (k *Custody) Token(ctx context.Context, userID string, r connectors.CustodyTokenReq) (connectors.CustodyToken, error) {
	var res TokenResult
	err := k.C.Call(ctx, OpToken, userID, TokenArgs{ConnectorID: r.ConnectorID, NodeID: r.NodeID, Tool: r.Tool, Purpose: r.Purpose, TaskID: r.TaskID}, &res)
	if err != nil {
		return connectors.CustodyToken{}, mapErr(err)
	}
	return connectors.CustodyToken{Secret: res.AccessToken, Expiry: time.Unix(res.ExpiresAt, 0)}, nil
}

// Revoke implements connectors.Custody.
func (k *Custody) Revoke(ctx context.Context, userID, connectorID string) error {
	return mapErr(k.C.Call(ctx, OpRevoke, userID, ConnectorArgs{ConnectorID: connectorID}, nil))
}

// Ping returns keyd's isolation level and version.
func (k *Custody) Ping(ctx context.Context) (PingResult, error) {
	var r PingResult
	err := k.C.Call(ctx, OpPing, "", nil, &r)
	return r, err
}

// Stats returns the admin statistics.
func (k *Custody) Stats(ctx context.Context) (Stats, error) {
	var r Stats
	err := k.C.Call(ctx, OpStats, "", nil, &r)
	return r, err
}

// Rotate creates a new data key version for the user.
func (k *Custody) Rotate(ctx context.Context, userID string) (int, error) {
	var r RotateResult
	err := k.C.Call(ctx, OpDEKRotate, userID, nil, &r)
	return r.DEKVer, mapErr(err)
}

// LeasePut gives keyd a private connector's key for at most 15 minutes.
func (k *Custody) LeasePut(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration, source string) (time.Time, error) {
	var r LeaseResult
	err := k.C.Call(ctx, OpLeasePut, userID, LeasePutArgs{ConnectorID: connectorID, DEK: dek, TTLs: int(ttl / time.Second), Source: source}, &r)
	if err != nil {
		return time.Time{}, mapErr(err)
	}
	return time.Unix(r.ExpiresAt, 0), nil
}

// LeaseDrop forgets the lease now (lock).
func (k *Custody) LeaseDrop(ctx context.Context, userID, connectorID string) error {
	return mapErr(k.C.Call(ctx, OpLeaseDrop, userID, ConnectorArgs{ConnectorID: connectorID}, nil))
}

// LeaseStatus reports whether a private connector is currently unlocked.
func (k *Custody) LeaseStatus(ctx context.Context, userID, connectorID string) (active bool, exp time.Time, err error) {
	var r LeaseResult
	if err := k.C.Call(ctx, OpLeaseState, userID, ConnectorArgs{ConnectorID: connectorID}, &r); err != nil {
		return false, time.Time{}, mapErr(err)
	}
	if !r.Active {
		return false, time.Time{}, nil
	}
	return true, time.Unix(r.ExpiresAt, 0), nil
}

// ZKEnable seals the connector under the user-held key and unlocks it.
func (k *Custody) ZKEnable(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration) (time.Time, error) {
	var r LeaseResult
	err := k.C.Call(ctx, OpZKEnable, userID, ZKArgs{ConnectorID: connectorID, DEK: dek, TTLs: int(ttl / time.Second)}, &r)
	if err != nil {
		return time.Time{}, mapErr(err)
	}
	return time.Unix(r.ExpiresAt, 0), nil
}

// ZKDisable returns a (unlocked) private connector to normal custody.
func (k *Custody) ZKDisable(ctx context.Context, userID, connectorID string) error {
	return mapErr(k.C.Call(ctx, OpZKDisable, userID, ZKArgs{ConnectorID: connectorID}, nil))
}

// mapErr turns protocol errors into the sentinel errors the connector and
// hub-key code understands.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	switch {
	case e.Code == CodeUnavailable:
		return fmt.Errorf("%w (%s)", connectors.ErrKeyUnavailable, e.Message)
	case e.Code == CodeLeaseMissing:
		return connectors.ErrLocked
	case e.Code == CodeNotFound:
		return connectors.ErrNotFound
	case e.Code == CodeAuthFailed:
		return connectors.ErrBadBlob
	case e.Code == CodeProvider && e.Detail == "expired":
		return connectors.ErrExpired
	case e.Code == CodeProvider && e.Detail == "disabled":
		return connectors.ErrDisabled
	case e.Code == CodeBadRequest && e.Detail == "wrong_type":
		return connectors.ErrWrongType
	case e.Code == CodeRateLimited:
		return fmt.Errorf("connectors: too many credential requests, retry in %d ms", e.RetryAfterMS)
	}
	return fmt.Errorf("connectors: %s", e.Message)
}
