package cloudagent

import (
	"context"

	"github.com/synus/hub/internal/llm"
)

// Keys resolves a user's hub-stored model key into a model client. It is
// satisfied by the hubkeys resolver.
type Keys interface {
	// Client returns a client for the user's hub-stored secret and the model to
	// use by default (the secret's default_model, possibly empty).
	Client(ctx context.Context, userID, secretID string) (llm.Client, string, error)
	// Default returns the user's default hub-stored model secret, if any.
	Default(ctx context.Context, userID string) (secretID string, ok bool, err error)
}
