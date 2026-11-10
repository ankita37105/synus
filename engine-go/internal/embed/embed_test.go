package embed

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}

func cosine(a, b []float32) float64 {
	var d float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
	}
	return d
}

func TestNewFallback(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		path string
	}{
		{"empty path", ""},
		{"missing file", filepath.Join(dir, "nope.onnx")},
		{"directory not file", dir},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := New(c.path)
			if err != nil {
				t.Fatalf("New(%q) error: %v", c.path, err)
			}
			if _, ok := e.(*hashEmbedder); !ok {
				t.Fatalf("expected hashEmbedder, got %T", e)
			}
			if e.Dim() != Dim || Dim != 384 {
				t.Fatalf("Dim = %d, want 384", e.Dim())
			}
		})
	}
}

func TestNewExistingModelWithoutVocabErrors(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(model, []byte("not a model"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := New(model)
	if err == nil || e != nil {
		t.Fatalf("expected error and nil embedder, got %v, %v", e, err)
	}
	if !strings.Contains(err.Error(), "load onnx model") || !strings.Contains(err.Error(), "vocab") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestHashEmbedProperties(t *testing.T) {
	e := newHashEmbedder()
	ctx := context.Background()

	t.Run("empty batch", func(t *testing.T) {
		out, err := e.Embed(ctx, nil)
		if err != nil || len(out) != 0 {
			t.Fatalf("got %v, %v", out, err)
		}
	})

	tests := []struct {
		name     string
		text     string
		wantZero bool
	}{
		{"simple", "hello world", false},
		{"unicode", "héllo 世界 ñ", false},
		{"punct only still tokens", "!!!", false},
		{"empty", "", true},
		{"whitespace only", "  \t\n ", true},
		{"control chars only", "\x00\x01\x02", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := e.Embed(ctx, []string{tc.text})
			if err != nil {
				t.Fatal(err)
			}
			if len(out) != 1 || len(out[0]) != Dim {
				t.Fatalf("shape wrong: %d", len(out))
			}
			n := norm(out[0])
			if tc.wantZero {
				if n != 0 {
					t.Fatalf("norm = %v, want 0", n)
				}
			} else if math.Abs(n-1) > 1e-5 {
				t.Fatalf("norm = %v, want 1", n)
			}
		})
	}
}

func TestHashEmbedDeterministicAndSemantics(t *testing.T) {
	e := newHashEmbedder()
	ctx := context.Background()
	out, err := e.Embed(ctx, []string{
		"The quick brown fox jumps",
		"the QUICK, brown fox jumps!",
		"The quick brown fox jumps",
		"quantum chromodynamics lattice gauge",
		"quick brown fox",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cosine(out[0], out[2]) < 0.9999 {
		t.Error("same text must be identical")
	}
	// Punctuation is tokenized (adds features), so only require high similarity.
	if c := cosine(out[0], out[1]); c < 0.6 {
		t.Errorf("case/punct variant too dissimilar: cos=%v", c)
	}
	if cosine(out[0], out[4]) <= cosine(out[0], out[3]) {
		t.Error("related text should be closer than unrelated")
	}
	if c := cosine(out[0], out[3]); c > 0.5 {
		t.Errorf("unrelated text too similar: %v", c)
	}
	ab, _ := e.Embed(ctx, []string{"alpha beta gamma delta", "delta gamma beta alpha"})
	if cosine(ab[0], ab[1]) > 0.9999 {
		t.Error("reordered text should differ due to bigrams")
	}
	// Pure case difference is identical.
	cs, _ := e.Embed(ctx, []string{"Hello World", "hello world"})
	if cosine(cs[0], cs[1]) < 0.9999 {
		t.Error("case must not matter")
	}
}

func TestHashEmbedContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := newHashEmbedder().Embed(ctx, []string{"a", "b"})
	if err == nil || out != nil {
		t.Fatalf("want ctx error, got %v %v", out, err)
	}
}

func TestHashEmbedConcurrent(t *testing.T) {
	e := newHashEmbedder()
	want, _ := e.Embed(context.Background(), []string{"concurrent text"})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := e.Embed(context.Background(), []string{"concurrent text"})
			if err != nil || cosine(got[0], want[0]) < 0.9999 {
				t.Errorf("mismatch: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestL2Normalize(t *testing.T) {
	tests := []struct {
		name string
		in   []float32
		want []float32
	}{
		{"3-4-5", []float32{3, 4}, []float32{0.6, 0.8}},
		{"zero untouched", []float32{0, 0, 0}, []float32{0, 0, 0}},
		{"negative", []float32{-2, 0}, []float32{-1, 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := append([]float32(nil), tc.in...)
			l2normalize(v)
			for i := range v {
				if math.Abs(float64(v[i]-tc.want[i])) > 1e-6 {
					t.Fatalf("got %v want %v", v, tc.want)
				}
			}
		})
	}
}

func TestFNV64(t *testing.T) {
	if fnv64("abc", fnvOffsetBucket) == fnv64("abc", fnvOffsetSign) {
		t.Error("bucket and sign hashes should differ")
	}
	// known FNV-1a 64 of "a"
	if got := fnv64("a", fnvOffsetBucket); got != 0xaf63dc4c8601ec8c {
		t.Errorf("fnv1a(a) = %x", got)
	}
}
