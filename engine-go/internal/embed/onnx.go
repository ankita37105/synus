package embed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

// maxSeqLen caps tokens per text. MiniLM was trained at 256; longer inputs are
// truncated. Keeping this bounded also bounds per-call memory on the small VPS.
const maxSeqLen = 256

// onnxEmbedder runs all-MiniLM-L6-v2 in-process via onnxruntime. The model
// outputs per-token hidden states; we mean-pool them over non-padding tokens
// and L2-normalize to get a sentence embedding.
//
// The ONNX C API session is not guaranteed goroutine-safe, so Run is serialized
// with a mutex. Embeddings are cheap (~ms) and callers batch, so this is fine
// for a single modest box.
type onnxEmbedder struct {
	mu      sync.Mutex
	session *ort.DynamicAdvancedSession
	tok     *wordPieceTokenizer
}

// ortInit guards the process-global ONNX runtime environment, which must be
// initialized exactly once before any session is created.
var (
	ortInitOnce sync.Once
	ortInitErr  error
)

func initORT() error {
	ortInitOnce.Do(func() {
		if lib := os.Getenv("ONNXRUNTIME_SHARED_LIBRARY_PATH"); lib != "" {
			ort.SetSharedLibraryPath(lib)
		}
		ortInitErr = ort.InitializeEnvironment()
	})
	return ortInitErr
}

// newONNXEmbedder loads the tokenizer (vocab.txt is expected alongside the
// model file) and opens an inference session against modelPath.
func newONNXEmbedder(modelPath string) (*onnxEmbedder, error) {
	vocabPath := filepath.Join(filepath.Dir(modelPath), "vocab.txt")
	tok, err := loadWordPieceTokenizer(vocabPath)
	if err != nil {
		return nil, fmt.Errorf("tokenizer: %w", err)
	}

	if err := initORT(); err != nil {
		return nil, fmt.Errorf("init onnxruntime: %w", err)
	}

	session, err := ort.NewDynamicAdvancedSession(
		modelPath,
		[]string{"input_ids", "attention_mask", "token_type_ids"},
		[]string{"last_hidden_state"},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}

	return &onnxEmbedder{session: session, tok: tok}, nil
}

func (*onnxEmbedder) Dim() int { return Dim }

// Close releases the ONNX session. It is not part of contracts.Embedder;
// callers that own the embedder lifecycle can type-assert and call it.
func (e *onnxEmbedder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session == nil {
		return nil
	}
	err := e.session.Destroy()
	e.session = nil
	return err
}

// Embed tokenizes the batch, pads every sequence to the batch's longest length,
// runs one forward pass, then mean-pools and L2-normalizes each row.
func (e *onnxEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	batch := len(texts)
	encoded := make([][]int64, batch)
	seqLen := 1
	for i, t := range texts {
		ids := e.tok.encode(t, maxSeqLen)
		encoded[i] = ids
		if len(ids) > seqLen {
			seqLen = len(ids)
		}
	}

	inputIDs := make([]int64, batch*seqLen)
	attnMask := make([]int64, batch*seqLen)
	tokTypes := make([]int64, batch*seqLen) // all-zero: single-segment input
	for i, ids := range encoded {
		row := i * seqLen
		for j, id := range ids {
			inputIDs[row+j] = id
			attnMask[row+j] = 1
		}
		// remaining positions stay at the pad id (0) with attention mask 0
	}

	inShape := ort.NewShape(int64(batch), int64(seqLen))
	idTensor, err := ort.NewTensor(inShape, inputIDs)
	if err != nil {
		return nil, fmt.Errorf("input_ids tensor: %w", err)
	}
	defer idTensor.Destroy()
	maskTensor, err := ort.NewTensor(inShape, attnMask)
	if err != nil {
		return nil, fmt.Errorf("attention_mask tensor: %w", err)
	}
	defer maskTensor.Destroy()
	typeTensor, err := ort.NewTensor(inShape, tokTypes)
	if err != nil {
		return nil, fmt.Errorf("token_type_ids tensor: %w", err)
	}
	defer typeTensor.Destroy()

	outShape := ort.NewShape(int64(batch), int64(seqLen), int64(Dim))
	outTensor, err := ort.NewEmptyTensor[float32](outShape)
	if err != nil {
		return nil, fmt.Errorf("output tensor: %w", err)
	}
	defer outTensor.Destroy()

	e.mu.Lock()
	err = e.session.Run(
		[]ort.ArbitraryTensor{idTensor, maskTensor, typeTensor},
		[]ort.ArbitraryTensor{outTensor},
	)
	e.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("onnx run: %w", err)
	}

	hidden := outTensor.GetData() // [batch * seqLen * Dim], row-major
	out := make([][]float32, batch)
	for i := 0; i < batch; i++ {
		vec := make([]float32, Dim)
		var count float32
		for j := 0; j < seqLen; j++ {
			if attnMask[i*seqLen+j] == 0 {
				continue
			}
			count++
			base := (i*seqLen + j) * Dim
			tokRow := hidden[base : base+Dim]
			for d := 0; d < Dim; d++ {
				vec[d] += tokRow[d]
			}
		}
		if count > 0 {
			for d := range vec {
				vec[d] /= count
			}
		}
		l2normalize(vec)
		out[i] = vec
	}
	return out, nil
}
