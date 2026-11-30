// Package evalkit is shared by the evaluation suites in evals/: committed
// fixtures (embedding vectors and recorded LLM replies), a fake model
// provider that replays them (or records them from a live gateway), an
// in-process Quipu server for tests and benchmarks, and the GitHub job
// summary writer.
//
// Fixtures hold only dataset text, vectors and model output: never a
// gateway address or a credential.
package evalkit

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// VectorEncoding is how fixture vectors are stored: little-endian int16
// fixed point (value * 32767, the vectors are L2-normalised so every
// component is in [-1, 1]), base64. The quantisation error (<= 1.5e-5 per
// component) does not change any ranking in the retrieval dataset.
const VectorEncoding = "int16-le-base64/32767"

// EncodeVector quantises v.
func EncodeVector(v []float32) string {
	b := make([]byte, 2*len(v))
	for i, x := range v {
		q := math.Round(float64(x) * 32767)
		q = math.Max(-32767, math.Min(32767, q))
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(q)))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// DecodeVector reverses EncodeVector.
func DecodeVector(s string) ([]float32, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b)%2 != 0 {
		return nil, fmt.Errorf("bad vector encoding")
	}
	v := make([]float32, len(b)/2)
	for i := range v {
		v[i] = float32(int16(binary.LittleEndian.Uint16(b[2*i:]))) / 32767
	}
	return v, nil
}

// Quantize returns v as it reads back from a fixture.
func Quantize(v []float32) []float32 {
	out, _ := DecodeVector(EncodeVector(v))
	return out
}

// Embeddings is an embedding fixture: text -> vector for one model.
type Embeddings struct {
	Model    string `json:"model"`
	Dim      int    `json:"dim"`
	Encoding string `json:"encoding"`
	// Generated is the date (YYYY-MM-DD) the vectors were computed.
	Generated string          `json:"generated"`
	Items     []EmbeddingItem `json:"items"`
	index     map[string][]float32
}

// EmbeddingItem is one text and its vector.
type EmbeddingItem struct {
	Text   string `json:"text"`
	Vector string `json:"v"`
}

// NewEmbeddings returns an empty fixture.
func NewEmbeddings(model string, dim int, generated string) *Embeddings {
	return &Embeddings{Model: model, Dim: dim, Encoding: VectorEncoding, Generated: generated, index: map[string][]float32{}}
}

// Get returns the vector of text.
func (e *Embeddings) Get(text string) ([]float32, bool) {
	v, ok := e.index[text]
	return v, ok
}

// Put stores the (quantised) vector of text.
func (e *Embeddings) Put(text string, v []float32) {
	if e.index == nil {
		e.index = map[string][]float32{}
	}
	e.index[text] = Quantize(v)
}

// Len is the number of texts.
func (e *Embeddings) Len() int { return len(e.index) }

func (e *Embeddings) build() error {
	if e.Encoding != VectorEncoding {
		return fmt.Errorf("fixture encoding %q, want %q", e.Encoding, VectorEncoding)
	}
	e.index = map[string][]float32{}
	for _, it := range e.Items {
		v, err := DecodeVector(it.Vector)
		if err != nil {
			return err
		}
		if len(v) != e.Dim {
			return fmt.Errorf("vector of %q has %d dimensions, want %d", it.Text, len(v), e.Dim)
		}
		e.index[it.Text] = v
	}
	return nil
}

func (e *Embeddings) flatten() {
	texts := make([]string, 0, len(e.index))
	for t := range e.index {
		texts = append(texts, t)
	}
	sort.Strings(texts)
	e.Items = e.Items[:0]
	for _, t := range texts {
		e.Items = append(e.Items, EmbeddingItem{Text: t, Vector: EncodeVector(e.index[t])})
	}
}

// MarshalJSON writes the items in text order.
func (e *Embeddings) MarshalJSON() ([]byte, error) {
	e.flatten()
	type plain Embeddings
	return json.Marshal((*plain)(e))
}

// UnmarshalJSON decodes and indexes the vectors.
func (e *Embeddings) UnmarshalJSON(b []byte) error {
	type plain Embeddings
	if err := json.Unmarshal(b, (*plain)(e)); err != nil {
		return err
	}
	return e.build()
}

// SaveGz writes v as gzip-compressed, indented JSON (deterministic: no
// timestamp in the gzip header).
func SaveGz(path string, v any) error {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(append(data, '\n')); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// LoadGz reads a file written by SaveGz into v.
func LoadGz(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer zr.Close()
	if err := json.NewDecoder(zr).Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
