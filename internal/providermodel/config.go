package providermodel

import (
	"github.com/easel/fizeau/internal/reasoning"
	"github.com/easel/fizeau/internal/sampling"
)

// ProviderConfig describes a single named provider.
type ProviderConfig struct {
	Type           string             `yaml:"type"`               // "openai", "openrouter", "lmstudio", "llama-server", "ds4", "omlx", "lucebox", "vllm", "rapid-mlx", "ollama", or "anthropic"
	BaseURL        string             `yaml:"base_url,omitempty"` // shorthand for one endpoint
	ServerInstance string             `yaml:"server_instance,omitempty"`
	Endpoints      []ProviderEndpoint `yaml:"endpoints,omitempty"`
	APIKey         string             `yaml:"api_key,omitempty"`
	Model          string             `yaml:"model,omitempty"`
	// IncludeByDefault overrides the catalog provider default. Nil means use
	// the catalog value for this provider type.
	IncludeByDefault *bool `yaml:"include_by_default,omitempty"`
	// Billing declares how this provider is paid for. Unknown provider types
	// must set this to fixed, per_token, or subscription.
	Billing string `yaml:"billing,omitempty"`
	// ModelPattern is a case-insensitive regex applied to auto-discovered model
	// IDs when Model is empty. The first matching model returned by /v1/models
	// is used. If the pattern matches nothing, the first available model is
	// used as a fallback.
	ModelPattern string            `yaml:"model_pattern,omitempty"`
	Headers      map[string]string `yaml:"headers"` // extra HTTP headers (OpenRouter, Azure)
	// Reasoning controls model-side reasoning with one scalar value.
	Reasoning reasoning.Reasoning `yaml:"reasoning,omitempty"`
	// MaxTokens is the maximum number of tokens the model may generate per turn.
	// Zero means use the provider's default.
	MaxTokens int `yaml:"max_tokens,omitempty"`
	// ContextWindow is the model's context window in tokens. Used to configure
	// automatic compaction: the compactor triggers when message history approaches
	// this limit. Zero means use the compaction package default (8192).
	ContextWindow int `yaml:"context_window,omitempty"`
	// Sampling overrides the harness defaults for sampling parameters.
	// Any nil/unset field falls through to harness/server defaults.
	Sampling *sampling.Profile `yaml:"sampling,omitempty"`
	// DailyTokenBudget caps total tokens (request + response) the provider
	// may consume per UTC daily window. Zero/absent disables predictive
	// exhaustion for this provider; the actual quota signal from the
	// upstream API is still respected. See fizeau-f2661619.
	DailyTokenBudget int `yaml:"daily_token_budget,omitempty"`
}

// ProviderEndpoint describes one serving endpoint for providers that can run
// across multiple host:port locations.
type ProviderEndpoint struct {
	Name           string `yaml:"name,omitempty"`
	BaseURL        string `yaml:"base_url"`
	ServerInstance string `yaml:"server_instance,omitempty"`
}
