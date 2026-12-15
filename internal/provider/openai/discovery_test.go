package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscoverModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "qwen3.5-27b", "object": "model"},
				{"id": "llama3.1-8b", "object": "model"},
			},
		})
	}))
	defer srv.Close()

	models, err := DiscoverModels(context.Background(), srv.URL+"/v1", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"qwen3.5-27b", "llama3.1-8b"}, models)
}

func TestDiscoverModels_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := DiscoverModels(context.Background(), srv.URL+"/v1", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
}

func TestRankModels(t *testing.T) {
	candidates := []string{"qwen3.5-27b", "llama3.1-8b", "deepseek-r1-distill-qwen-32b"}

	t.Run("no pattern no catalog returns original order", func(t *testing.T) {
		ranked, err := RankModels(candidates, nil, "")
		require.NoError(t, err)
		require.Len(t, ranked, 3)
		assert.Equal(t, "qwen3.5-27b", ranked[0].ID)
		assert.Equal(t, 1, ranked[0].Score)
	})

	t.Run("pattern match raises score", func(t *testing.T) {
		ranked, err := RankModels(candidates, nil, "llama")
		require.NoError(t, err)
		assert.Equal(t, "llama3.1-8b", ranked[0].ID)
		assert.Equal(t, 2, ranked[0].Score)
		assert.True(t, ranked[0].PatternMatch)
	})

	t.Run("case insensitive pattern", func(t *testing.T) {
		ranked, err := RankModels(candidates, nil, "DEEPSEEK")
		require.NoError(t, err)
		assert.Equal(t, "deepseek-r1-distill-qwen-32b", ranked[0].ID)
	})

	t.Run("catalog recognized is highest score", func(t *testing.T) {
		known := map[string]string{"deepseek-r1-distill-qwen-32b": "code-high"}
		ranked, err := RankModels(candidates, known, "")
		require.NoError(t, err)
		assert.Equal(t, "deepseek-r1-distill-qwen-32b", ranked[0].ID)
		assert.Equal(t, 3, ranked[0].Score)
		assert.Equal(t, "code-high", ranked[0].CatalogRef)
	})

	t.Run("catalog beats pattern", func(t *testing.T) {
		known := map[string]string{"llama3.1-8b": "code-economy"}
		ranked, err := RankModels(candidates, known, "qwen")
		require.NoError(t, err)
		assert.Equal(t, "llama3.1-8b", ranked[0].ID)
		assert.Equal(t, 3, ranked[0].Score)
	})

	t.Run("no match falls back to first uncategorized", func(t *testing.T) {
		ranked, err := RankModels(candidates, nil, "gpt-4o")
		require.NoError(t, err)
		assert.Equal(t, "qwen3.5-27b", ranked[0].ID)
	})

	t.Run("empty candidates", func(t *testing.T) {
		ranked, err := RankModels(nil, nil, "qwen")
		require.NoError(t, err)
		assert.Empty(t, ranked)
		assert.Equal(t, "", SelectModel(ranked))
	})

	t.Run("invalid pattern returns error", func(t *testing.T) {
		_, err := RankModels(candidates, nil, "[invalid")
		require.Error(t, err)
	})
}

func TestSelectModel(t *testing.T) {
	t.Run("returns first model ID", func(t *testing.T) {
		ranked := []ScoredModel{{ID: "qwen3.5-27b", Score: 3}, {ID: "llama3.1-8b", Score: 1}}
		assert.Equal(t, "qwen3.5-27b", SelectModel(ranked))
	})

	t.Run("empty list returns empty string", func(t *testing.T) {
		assert.Equal(t, "", SelectModel(nil))
	})
}

func TestSelectModelSkipsFastVariants(t *testing.T) {
	ranked := []ScoredModel{
		{ID: "grok-4.5-fast", Score: 3},
		{ID: "x-ai/grok-4.7-fast", Score: 3},
		{ID: "  ", Score: 1},
		{ID: "grok-4.5", Score: 3},
	}
	assert.Equal(t, "grok-4.5", SelectModel(ranked))

	onlyFast := []ScoredModel{
		{ID: "grok-4.5-fast", Score: 3},
		{ID: "composer-2.5-fast", Score: 3},
	}
	assert.Equal(t, "", SelectModel(onlyFast))
}

func TestSelectModelRefusesFastOnlyDiscovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "grok-4.5-fast"},
				{"id": "x-ai/grok-4.7-fast"},
			},
		})
	}))
	defer srv.Close()

	p := New(Config{
		BaseURL:     srv.URL + "/v1",
		KnownModels: map[string]string{"grok-4.5-fast": "grok-4.5-fast"},
	})
	_, err := p.resolveModel(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to auto-select a fast variant")

	mixed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "grok-4.5-fast"},
				{"id": "grok-4.5"},
			},
		})
	}))
	defer mixed.Close()

	picked := New(Config{
		BaseURL:     mixed.URL + "/v1",
		KnownModels: map[string]string{"grok-4.5-fast": "grok-4.5-fast"},
	})
	model, err := picked.resolveModel(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "grok-4.5", model)
}

func TestProvider_LazyModelDiscovery(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			callCount++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"object": "list",
				"data": []map[string]interface{}{
					{"id": "discovered-model-1", "object": "model"},
				},
			})
			return
		}
		// Reject actual chat requests in this unit test
		http.Error(w, "not a chat test", http.StatusBadRequest)
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL + "/v1", APIKey: "test"})

	// First resolveModel call triggers discovery.
	m, err := p.resolveModel(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "discovered-model-1", m)
	assert.Equal(t, 1, callCount)

	// Second call should hit the cache — no additional HTTP request.
	m2, err := p.resolveModel(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "discovered-model-1", m2)
	assert.Equal(t, 1, callCount, "discovery endpoint should only be called once")
}

func TestProvider_ModelPatternFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "llama3.1-8b"},
				{"id": "qwen3.5-27b"},
			},
		})
	}))
	defer srv.Close()

	p := New(Config{BaseURL: srv.URL + "/v1", ModelPattern: "qwen"})
	m, err := p.resolveModel(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "qwen3.5-27b", m)

	// Full list should be available after resolution.
	discovered := p.DiscoveredModels()
	require.Len(t, discovered, 2)
	assert.Equal(t, "qwen3.5-27b", discovered[0].ID) // pattern-matched, ranked first
	assert.True(t, discovered[0].PatternMatch)
}

func TestProvider_KnownModelsCatalogRank(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"object": "list",
			"data": []map[string]interface{}{
				{"id": "llama3.1-8b"},
				{"id": "gpt-4o"},
				{"id": "qwen3.5-27b"},
			},
		})
	}))
	defer srv.Close()

	// Simulate catalog recognizing gpt-4o.
	known := map[string]string{"gpt-4o": "code-high"}
	p := New(Config{BaseURL: srv.URL + "/v1", KnownModels: known})
	m, err := p.resolveModel(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "gpt-4o", m) // catalog-recognized should be selected

	discovered := p.DiscoveredModels()
	require.Len(t, discovered, 3)
	assert.Equal(t, "gpt-4o", discovered[0].ID)
	assert.Equal(t, "code-high", discovered[0].CatalogRef)
	assert.Equal(t, 3, discovered[0].Score)
}

// lmStudioServer returns an httptest server that serves /api/v0/models/{model}
// with the given loaded and max context lengths.
func lmStudioServer(loaded, max int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v0/models/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":                    strings.TrimPrefix(r.URL.Path, "/api/v0/models/"),
			"loaded_context_length": loaded,
			"max_context_length":    max,
		})
	}))
}

// omlxServer returns an httptest server that serves /v1/models/status with
// a single model entry.
func omlxServer(modelID string, maxContext, maxTokens int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"models": []map[string]interface{}{
				{
					"id":                 modelID,
					"max_context_window": maxContext,
					"max_tokens":         maxTokens,
				},
			},
		})
	}))
}

// openrouterServer returns an httptest server that serves /models with
// model metadata including context_length and top_provider.max_completion_tokens.
func openrouterServer(modelID string, contextLen, maxTokens int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{
				{
					"id":             modelID,
					"context_length": contextLen,
					"top_provider": map[string]interface{}{
						"max_completion_tokens": maxTokens,
					},
				},
			},
		})
	}))
}

func TestLookupModelLimits_LMStudio_Explicit(t *testing.T) {
	srv := lmStudioServer(8192, 32768)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "lmstudio", "", nil, "qwen3.5-27b")
	require.Equal(t, 8192, limits.ContextLength)
	assert.Equal(t, 0, limits.MaxCompletionTokens)
}

func TestLookupModelLimits_LMStudio_PrefersLoadedContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v0/models/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":                    strings.TrimPrefix(r.URL.Path, "/api/v0/models/"),
			"loaded_context_length": 4096,
			"max_context_length":    32768,
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "lmstudio", "", nil, "test-model")
	require.Equal(t, 4096, limits.ContextLength)
}

func TestLookupModelLimits_LMStudio_FallsBackToMax(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v0/models/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":                    strings.TrimPrefix(r.URL.Path, "/api/v0/models/"),
			"loaded_context_length": 0,
			"max_context_length":    32768,
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "lmstudio", "", nil, "test-model")
	require.Equal(t, 32768, limits.ContextLength)
}

func TestLookupModelLimits_LMStudio_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "lmstudio", "", nil, "nonexistent")
	assert.Equal(t, limits.ContextLength, 0)
	assert.Equal(t, limits.MaxCompletionTokens, 0)
}

func TestLookupModelLimits_OMLX_Explicit(t *testing.T) {
	srv := omlxServer("Qwen3.5-27B-4bit", 16384, 8192)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "omlx", "", nil, "Qwen3.5-27B-4bit")
	require.Equal(t, 16384, limits.ContextLength)
	assert.Equal(t, 8192, limits.MaxCompletionTokens)
}

func TestLookupModelLimits_OMLX_CaseInsensitive(t *testing.T) {
	srv := omlxServer("Qwen3.5-27B-4bit", 16384, 8192)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "omlx", "", nil, "qwen3.5-27b-4bit")
	require.Equal(t, 16384, limits.ContextLength)
}

func TestLookupModelLimits_OMLX_ModelNotFound(t *testing.T) {
	srv := omlxServer("Qwen3.5-27B-4bit", 16384, 8192)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "omlx", "", nil, "nonexistent-model")
	assert.Equal(t, 0, limits.ContextLength)
	assert.Equal(t, 0, limits.MaxCompletionTokens)
}

func TestLookupModelLimits_OMLX_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "service error", http.StatusInternalServerError)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "omlx", "", nil, "test-model")
	assert.Equal(t, 0, limits.ContextLength)
}

func TestLookupModelLimits_OpenRouter_Explicit(t *testing.T) {
	srv := openrouterServer("openai/gpt-4o", 128000, 4096)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "openrouter", "sk-test-key", nil, "openai/gpt-4o")
	require.Equal(t, 128000, limits.ContextLength)
	assert.Equal(t, 4096, limits.MaxCompletionTokens)
}

func TestLookupModelLimits_OpenRouter_WithHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		require.Equal(t, "test-header-value", r.Header.Get("X-Custom-Header"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"data": []map[string]interface{}{
				{
					"id":             "model-1",
					"context_length": 2048,
					"top_provider": map[string]interface{}{
						"max_completion_tokens": 1024,
					},
				},
			},
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	headers := map[string]string{"X-Custom-Header": "test-header-value"}
	limits := LookupModelLimits(ctx, srv.URL+"/v1", "openrouter", "sk-test", headers, "model-1")
	require.Equal(t, 2048, limits.ContextLength)
	assert.Equal(t, 1024, limits.MaxCompletionTokens)
}

func TestLookupModelLimits_OpenRouter_NormalizeID(t *testing.T) {
	srv := openrouterServer("anthropic/claude-opus", 200000, 4096)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "openrouter", "sk-test", nil, "anthropic/claude.opus")
	require.Equal(t, 200000, limits.ContextLength)
}

func TestLookupModelLimits_OpenRouter_ModelNotFound(t *testing.T) {
	srv := openrouterServer("openai/gpt-4o", 128000, 4096)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, srv.URL+"/v1", "openrouter", "sk-test", nil, "nonexistent-model")
	assert.Equal(t, 0, limits.ContextLength)
}

func TestLookupModelLimits_UnknownProvider(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	limits := LookupModelLimits(ctx, "http://localhost:9999/v1", "unknown-provider", "", nil, "test-model")
	assert.Equal(t, 0, limits.ContextLength)
	assert.Equal(t, 0, limits.MaxCompletionTokens)
}

func TestProbeProviderFlavor_ExplicitConfig(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://localhost:9999/v1", "lmstudio")
	assert.Equal(t, "lmstudio", result)
}

func TestProbeProviderFlavor_LMStudioPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://localhost:1234/v1", "")
	assert.Equal(t, "lmstudio", result)
}

func TestProbeProviderFlavor_OMLXPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://localhost:1235/v1", "")
	assert.Equal(t, "omlx", result)
}

func TestProbeProviderFlavor_OllamaPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://localhost:11434", "")
	assert.Equal(t, "ollama", result)
}

func TestProbeProviderFlavor_VLLMPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://localhost:8000/v1", "")
	assert.Equal(t, "vllm", result)
}

func TestProbeProviderFlavor_OpenRouterURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "https://openrouter.ai/api/v1", "")
	assert.Equal(t, "openrouter", result)
}

func TestProbeProviderFlavor_AnthropicURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "https://api.anthropic.com/v1", "")
	assert.Equal(t, "anthropic", result)
}

func TestProbeProviderFlavor_OpenAIURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "https://api.openai.com/v1", "")
	assert.Equal(t, "openai", result)
}

func TestProbeProviderFlavor_ConcurrentProbes_LMStudio(t *testing.T) {
	srv := lmStudioServer(8192, 32768)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, srv.URL, "")
	assert.Equal(t, "lmstudio", result)
}

func TestProbeProviderFlavor_ConcurrentProbes_OMLX(t *testing.T) {
	srv := omlxServer("qwen3.5-27b", 16384, 8192)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, srv.URL+"/v1", "")
	assert.Equal(t, "omlx", result)
}

func TestProbeProviderFlavor_RaceResolution(t *testing.T) {
	t.Run("first responder wins", func(t *testing.T) {
		srvOMLX := omlxServer("qwen", 16384, 8192)
		defer srvOMLX.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		result := ProbeProviderFlavor(ctx, srvOMLX.URL+"/v1", "")
		assert.NotEmpty(t, result)
		assert.Equal(t, "omlx", result)
	})
}

func TestProbeProviderFlavor_InvalidURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "not a valid url", "")
	assert.Equal(t, "", result)
}

func TestProbeProviderFlavor_Localhost127(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://127.0.0.1:1234/v1", "")
	assert.Equal(t, "lmstudio", result)
}

func TestProbeProviderFlavor_LocalhostIPv6(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://[::1]:1234/v1", "")
	assert.Equal(t, "lmstudio", result)
}

func TestProbeProviderFlavor_NoPort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://unknown-host.local/v1", "")
	assert.Equal(t, "", result)
}

func TestProbeProviderFlavor_UnreachableHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	result := ProbeProviderFlavor(ctx, "http://unreachable-host-12345:9999/v1", "")
	assert.Equal(t, "", result)
}
