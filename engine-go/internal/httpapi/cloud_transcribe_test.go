package httpapi

import (
	"context"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/transcribe"
)

type secretsOnly struct {
	contracts.Store
	secs []contracts.Secret
}

func (s secretsOnly) ListSecrets(context.Context, string) ([]contracts.Secret, error) {
	return s.secs, nil
}

type revealKeys struct{ keys map[string]string }

func (revealKeys) Client(context.Context, string, string) (llm.Client, string, error) {
	return nil, "", errors.New("unused")
}
func (revealKeys) Default(context.Context, string) (string, bool, error) { return "", false, nil }
func (r revealKeys) Reveal(_ context.Context, _, id string) (hubkeys.Meta, string, error) {
	return hubkeys.Meta{}, r.keys[id], nil
}

func sec(id, meta string) contracts.Secret {
	return contracts.Secret{ID: id, Kind: "model", Meta: []byte(meta)}
}

func TestTranscribeResolverPicksKey(t *testing.T) {
	st := secretsOnly{secs: []contracts.Secret{
		sec("anth", `{"storage":"hub","provider":"anthropic"}`),
		sec("node", `{"storage":"node","provider":"openai"}`),
		sec("groq", `{"storage":"hub","provider":"groq"}`),
		sec("oai", `{"storage":"hub","provider":"openai"}`),
	}}
	keys := revealKeys{keys: map[string]string{"anth": "k-a", "node": "k-n", "groq": "k-g", "oai": "k-o"}}
	res := transcribeResolver(st, keys, nil)
	ctx := context.Background()

	p, err := res(ctx, "u", "oai")
	if err != nil || p.APIKey != "k-o" {
		t.Fatalf("preferred supported key: %+v %v", p, err)
	}
	if p, err = res(ctx, "u", "anth"); err != nil || p.APIKey != "k-g" {
		t.Fatalf("unsupported preferred should fall back to first supported: %+v %v", p, err)
	}
	if p, err = res(ctx, "u", ""); err != nil || p.APIKey != "k-g" {
		t.Fatalf("no preference: %+v %v", p, err)
	}

	none := transcribeResolver(secretsOnly{secs: st.secs[:2]}, keys, nil)
	if _, err = none(ctx, "u", "anth"); !errors.Is(err, transcribe.ErrNoProvider) {
		t.Fatalf("err = %v", err)
	}
}
