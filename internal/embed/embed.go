package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"strings"

	"qamem/internal/textutil"
)

type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
	Name() string
}

type Hash struct{ Dim int }

func (h Hash) Name() string { return fmt.Sprintf("hash-%d", h.Dim) }

func (h Hash) Embed(_ context.Context, text string) ([]float32, error) {
	v := make([]float32, h.Dim)
	for _, tok := range textutil.Tokens(text) {
		f := fnv.New64a()
		f.Write([]byte(tok))
		s := f.Sum64()
		sign := float32(1)
		if s>>63 == 1 {
			sign = -1
		}
		v[int(s%uint64(h.Dim))] += sign
	}
	return Normalize(v), nil
}

func Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	n := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= n
	}
	return v
}

type HTTP struct {
	BaseURL string
	APIKey  string
	Model   string
	Client  *http.Client
}

func (h *HTTP) Name() string { return h.Model }

func (h *HTTP) Embed(ctx context.Context, text string) ([]float32, error) {
	body, err := json.Marshal(map[string]any{"model": h.Model, "input": text})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.BaseURL, "/")+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.APIKey)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("embedding status %d: %s", resp.StatusCode, b)
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Data) == 0 || len(out.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("embedding response empty")
	}
	return Normalize(out.Data[0].Embedding), nil
}
