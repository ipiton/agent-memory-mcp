package embedder

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"go.uber.org/zap"
)

type ollamaAdapter struct {
	embedder *Embedder
	model    string
}

func (a ollamaAdapter) name() string {
	return "ollama/" + strings.TrimSuffix(a.model, ":latest")
}

func (a ollamaAdapter) modelID() string {
	return a.embedder.ollamaModelID(a.model)
}

func (a ollamaAdapter) embed(ctx context.Context, text, _ string) ([]float32, error) {
	payload := map[string]any{
		"model":  a.model,
		"prompt": text,
	}

	for attempt := 0; attempt <= a.embedder.config.MaxRetries; attempt++ {
		if attempt > 0 {
			if err := a.waitRetry(ctx, "Retrying Ollama embed, model may be loading", attempt); err != nil {
				return nil, err
			}
		}

		var response ollamaEmbeddingResponse
		connected, err := a.post(ctx, a.singleEndpoint(), payload, &response)
		if err != nil {
			if attempt < a.embedder.config.MaxRetries && modelMayBeLoading(err, connected) {
				continue
			}
			return nil, fmt.Errorf("ollama %s request failed: %w", a.model, err)
		}
		if len(response.Embedding) == 0 {
			if attempt < a.embedder.config.MaxRetries {
				a.embedder.logger.Warn("Ollama returned empty embedding, model may be loading", zap.String("model", a.model))
				continue
			}
			return nil, fmt.Errorf("ollama %s returned empty embedding after retries", a.model)
		}
		return float64SliceToFloat32(response.Embedding), nil
	}

	return nil, fmt.Errorf("ollama %s: all retries exhausted", a.model)
}

func (a ollamaAdapter) batchEmbed(ctx context.Context, texts []string, _ string) ([][]float32, error) {
	const subBatchSize = 10

	allEmbeddings := make([][]float32, len(texts))
	for start := 0; start < len(texts); start += subBatchSize {
		end := start + subBatchSize
		if end > len(texts) {
			end = len(texts)
		}
		embeddings, err := a.embedSubBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		copy(allEmbeddings[start:end], embeddings)
	}
	return allEmbeddings, nil
}

func (a ollamaAdapter) embedSubBatch(ctx context.Context, texts []string) ([][]float32, error) {
	payload := map[string]any{
		"model": a.model,
		"input": texts,
	}

	for attempt := 0; attempt <= a.embedder.config.MaxRetries; attempt++ {
		if attempt > 0 {
			if err := a.waitRetry(ctx, "Retrying Ollama batch embed, model may be loading", attempt); err != nil {
				return nil, err
			}
		}

		var response ollamaBatchEmbeddingResponse
		connected, err := a.post(ctx, a.batchEndpoint(), payload, &response)
		if err != nil {
			if attempt < a.embedder.config.MaxRetries && modelMayBeLoading(err, connected) {
				continue
			}
			return nil, fmt.Errorf("ollama %s batch request failed: %w", a.model, err)
		}
		if len(response.Embeddings) == 0 || len(response.Embeddings[0]) == 0 {
			if attempt < a.embedder.config.MaxRetries {
				a.embedder.logger.Warn("Ollama batch returned empty embeddings, model may be loading", zap.String("model", a.model))
				continue
			}
			return nil, fmt.Errorf("ollama %s batch returned empty embeddings after retries", a.model)
		}
		if len(response.Embeddings) != len(texts) {
			return nil, fmt.Errorf("ollama %s batch: got %d embeddings for %d texts", a.model, len(response.Embeddings), len(texts))
		}

		embeddings := make([][]float32, len(response.Embeddings))
		for i, embedding := range response.Embeddings {
			if len(embedding) != a.embedder.Dimension {
				return nil, fmt.Errorf("ollama %s dimension mismatch at index %d: got %d, expected %d", a.model, i, len(embedding), a.embedder.Dimension)
			}
			embeddings[i] = float64SliceToFloat32(embedding)
		}
		return embeddings, nil
	}

	return nil, fmt.Errorf("ollama %s batch: all retries exhausted", a.model)
}

func (a ollamaAdapter) singleEndpoint() string {
	return strings.TrimRight(a.embedder.config.OllamaBaseURL, "/") + "/api/embeddings"
}

func (a ollamaAdapter) batchEndpoint() string {
	return strings.TrimRight(a.embedder.config.OllamaBaseURL, "/") + "/api/embed"
}

// A closed port on Windows can consume the whole HTTP timeout before
// Winsock reports refusal. Distinguish that from a slow model after connect.
func (a ollamaAdapter) post(ctx context.Context, endpoint string, payload, response any) (bool, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	err := a.embedder.postJSON(httptrace.WithClientTrace(ctx, trace), endpoint, nil, payload, response)
	return connected.Load(), err
}

// modelMayBeLoading tells a failure worth waiting out from one that will not pass
// by itself: nothing listening, or a server without this model. On a machine with
// no model, waiting would delay every write and search that goes on without vectors.
func modelMayBeLoading(err error, connected bool) bool {
	var op *net.OpError
	if errors.Is(err, syscall.ECONNREFUSED) || (!connected && errors.Is(err, context.DeadlineExceeded)) ||
		(errors.As(err, &op) && op.Op == "dial") {
		return false
	}
	var status *providerStatusError
	return !errors.As(err, &status) || status.status != http.StatusNotFound
}

func (a ollamaAdapter) waitRetry(ctx context.Context, message string, attempt int) error {
	delay := time.Duration(attempt*2) * time.Second
	a.embedder.logger.Info(message,
		zap.String("model", a.model),
		zap.Int("attempt", attempt+1),
		zap.Duration("delay", delay),
	)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
