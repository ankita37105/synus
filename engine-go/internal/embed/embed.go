// Package embed produces 384-dimensional sentence embeddings locally and
// in-process, with zero external API cost.
//
// Two backends implement contracts.Embedder:
//
//   - onnxEmbedder  — the primary path. Loads an all-MiniLM-L6-v2 int8 ONNX
//     model, runs a WordPiece tokenizer, mean-pools the token hidden states
//     weighted by the attention mask, then L2-normalizes.
//   - hashEmbedder  — a deterministic, dependency-free fallback used when no
//     model file is present. It feature-hashes tokens (and token bigrams) into
//     a signed 384-dim bag and L2-normalizes, so the whole system boots and
//     runs with zero model download.
//
// New picks the backend from whether modelPath points at an existing file.
package embed

import (
	"context"
	"fmt"
	"math"
	"os"

	"github.com/nexus/engine/internal/contracts"
)

// Dim is the embedding dimensionality. Fixed by the model (all-MiniLM-L6-v2)
// and by the sqlite-vec column `embedding float[384]` in the data model.
const Dim = 384

// New returns an Embedder. If modelPath is empty or does not point at an
// existing file, a deterministic offline fallback is returned (nil error) so
// the system runs without any model download. Otherwise the ONNX model is
// loaded and an error is returned only if that load fails.
func New(modelPath string) (contracts.Embedder, error) {
	if modelPath == "" || !fileExists(modelPath) {
		return newHashEmbedder(), nil
	}
	e, err := newONNXEmbedder(modelPath)
	if err != nil {
		return nil, fmt.Errorf("embed: load onnx model %q: %w", modelPath, err)
	}
	return e, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ---- deterministic offline fallback ----

// hashEmbedder implements contracts.Embedder with signed feature hashing. It
// needs no model, no vocabulary and no CGO, and is fully deterministic: the
// same text always maps to the same vector, so cosine similarity is stable
// across restarts.
type hashEmbedder struct{}

func newHashEmbedder() *hashEmbedder { return &hashEmbedder{} }

func (*hashEmbedder) Dim() int { return Dim }

func (*hashEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out[i] = hashEmbed(t)
	}
	return out, nil
}

// hashEmbed maps text to a signed 384-dim bag-of-features vector. It mixes in
// adjacent-token bigrams so short phrases with shared words still separate, and
// L2-normalizes the result (empty text yields the zero vector).
func hashEmbed(text string) []float32 {
	v := make([]float32, Dim)
	toks := basicTokenize(text)

	add := func(feature string) {
		bucket := fnv64(feature, fnvOffsetBucket) % uint64(Dim)
		var sign float32 = 1
		if fnv64(feature, fnvOffsetSign)&1 == 1 {
			sign = -1
		}
		v[bucket] += sign
	}

	for i, tok := range toks {
		add(tok)
		if i+1 < len(toks) {
			add(tok + "\x1f" + toks[i+1]) // unit-separator keeps bigrams distinct
		}
	}
	l2normalize(v)
	return v
}

// FNV-1a with selectable offset basis, so the same string yields independent
// bucket and sign hashes.
const (
	fnvPrime        uint64 = 1099511628211
	fnvOffsetBucket uint64 = 14695981039346656037
	fnvOffsetSign   uint64 = 1099511628211
)

func fnv64(s string, offset uint64) uint64 {
	h := offset
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

// ---- shared math ----

// l2normalize scales v to unit length in place. A zero vector is left as-is.
func l2normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}
