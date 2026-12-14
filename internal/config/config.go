// Package config provides multi-provider configuration loading for agent.
// Supports named providers, environment variable expansion, and compatibility
// with the old flat config format.
package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	agent "github.com/easel/fizeau/internal/core"
	"github.com/easel/fizeau/internal/modelcatalog"
	_ "github.com/easel/fizeau/internal/provider/anthropic"
	"github.com/easel/fizeau/internal/provider/ds4"
	"github.com/easel/fizeau/internal/provider/limits"
	"github.com/easel/fizeau/internal/provider/llamaserver"
	"github.com/easel/fizeau/internal/provider/lmstudio"
	"github.com/easel/fizeau/internal/provider/lucebox"
	"github.com/easel/fizeau/internal/provider/ollama"
	"github.com/easel/fizeau/internal/provider/omlx"
	_ "github.com/easel/fizeau/internal/provider/openai"
	"github.com/easel/fizeau/internal/provider/openrouter"
	"github.com/easel/fizeau/internal/provider/rapidmlx"
	provregistry "github.com/easel/fizeau/internal/provider/registry"
	"github.com/easel/fizeau/internal/provider/vllm"
	"github.com/easel/fizeau/internal/providermodel"
	"github.com/easel/fizeau/internal/reasoning"
	"github.com/easel/fizeau/internal/safefs"
	"github.com/easel/fizeau/internal/sampling"
	"github.com/easel/fizeau/internal/serverinstance"
	"github.com/easel/fizeau/telemetry"
	"gopkg.in/yaml.v3"
)

type ProviderConfig = providermodel.ProviderConfig

// SamplingProfile is the canonical sampling-overrides bundle. The type
// itself lives in internal/sampling so model-catalog entries and provider
// config can share it without a circular import; this alias preserves the
// existing config.SamplingProfile spelling for callers.
type SamplingProfile = sampling.Profile

type ProviderEndpoint = providermodel.ProviderEndpoint

// EndpointConfig describes one endpoint-first serving target. Unlike
// ProviderConfig, endpoint blocks do not require a user-facing provider name
// or a configured model; routing discovers live model IDs from /v1/models.
type EndpointConfig struct {
	Name           string              `yaml:"name,omitempty"`
	Type           string              `yaml:"type"`
	Host           string              `yaml:"host,omitempty"`
	Port           int                 `yaml:"port,omitempty"`
	BaseURL        string              `yaml:"base_url,omitempty"`
	ServerInstance string              `yaml:"server_instance,omitempty"`
	APIKey         string              `yaml:"api_key,omitempty"`
	Headers        map[string]string   `yaml:"headers,omitempty"`
	Reasoning      reasoning.Reasoning `yaml:"reasoning,omitempty"`
}

// ImportMetadata records the last import source for drift detection.
type ImportMetadata struct {
	// Source is the import source ("pi" or "opencode").
	Source string `yaml:"source"`
	// Timestamp is when the import occurred (RFC3339).
	Timestamp string `yaml:"timestamp"`
	// SourceHash is the truncated SHA-256 of the source files.
	SourceHash string `yaml:"source_hash"`
}

// ModelCatalogConfig configures how the shared model catalog is loaded.
type ModelCatalogConfig struct {
	Manifest string `yaml:"manifest,omitempty"`
}

type ToolsConfig struct {
	Bash BashToolConfig `yaml:"bash,omitempty"`
}

// SkillsConfig configures discovery of SKILL.md progressive-disclosure
// skills.
type SkillsConfig struct {
	// Dir is the skills directory. Empty defaults to ".fizeau/skills"
	// relative to the work directory; "-" disables skill discovery
	// even when a directory exists. The FIZEAU_SKILLS_DIR environment
	// variable overrides this value when set.
	Dir string `yaml:"dir,omitempty"`
}

type BashToolConfig struct {
	OutputFilter BashOutputFilterConfig `yaml:"output_filter,omitempty"`
}

type BashOutputFilterConfig struct {
	Mode         string `yaml:"mode,omitempty"`
	RTKBinary    string `yaml:"rtk_binary,omitempty"`
	MaxBytes     int    `yaml:"max_bytes,omitempty"`
	RawOutputDir string `yaml:"raw_output_dir,omitempty"`
}

// RoutingConfig configures model-first route selection defaults.
type RoutingConfig struct {
	// DefaultModel is the default requested model-route key to use when the
	// caller does not set --model or --provider.
	DefaultModel string `yaml:"default_model,omitempty"`

	// HealthCooldown controls how long a failed candidate remains deprioritized
	// before it is retried.
	HealthCooldown string `yaml:"health_cooldown,omitempty"`

	// AllowMetered permits pay-per-token providers to participate in unpinned
	// automatic routing when their include_by_default setting also allows it.
	// The zero value is false.
	AllowMetered bool `yaml:"allow_metered,omitempty"`

	// HistoryWindow controls how far back observed routing history is sampled
	// when scoring healthy candidates.
	HistoryWindow string `yaml:"history_window,omitempty"`

	// ProbeTimeout controls provider availability/model probes.
	ProbeTimeout string `yaml:"probe_timeout,omitempty"`

	// ReliabilityWeight weights recent success history when scoring healthy
	// candidates.
	ReliabilityWeight float64 `yaml:"reliability_weight,omitempty"`

	// PerformanceWeight weights observed latency/throughput when scoring healthy
	// candidates.
	PerformanceWeight float64 `yaml:"performance_weight,omitempty"`

	// LoadWeight weights recent selection volume when balancing healthy
	// candidates.
	LoadWeight float64 `yaml:"load_weight,omitempty"`

	// CostWeight weights observed known cost when balancing healthy candidates.
	CostWeight float64 `yaml:"cost_weight,omitempty"`

	// CapabilityWeight weights model benchmark capability (swe_bench_verified)
	// when scoring healthy candidates.
	CapabilityWeight float64 `yaml:"capability_weight"`
}

// BackendPoolConfig describes a named routing target that selects one provider
// before a run using a specified strategy.
type BackendPoolConfig struct {
	// Model is the concrete model override attached to this backend pool.
	Model string `yaml:"model,omitempty"`

	// Providers is the ordered list of named provider references.
	Providers []string `yaml:"providers"`

	// Strategy is the provider selection algorithm: "round-robin" or
	// "first-available". Defaults to "first-available" if empty.
	Strategy string `yaml:"strategy,omitempty"`
}

// ProviderOverrides are per-run overrides applied before building a provider.
type ProviderOverrides struct {
	Model           string
	AllowDeprecated bool
}

const (
	projectConfigDir    = ".fizeau"
	globalConfigDirName = "fizeau"
)

func ProjectConfigDirName() string {
	return projectConfigDir
}

func GlobalConfigDirName() string {
	return globalConfigDirName
}

func DefaultSessionLogDir() string {
	return filepath.Join(projectConfigDir, "sessions")
}

func ProjectConfigPath(workDir string) string {
	return filepath.Join(workDir, projectConfigDir, "config.yaml")
}

func GlobalConfigPath(home string) string {
	return filepath.Join(home, ".config", globalConfigDirName, "config.yaml")
}

func ProjectRouteHealthPath(workDir, routeKey string) string {
	return filepath.Join(workDir, projectConfigDir, "route-health-"+routeKey+".json")
}

func ProjectRouteStateCounterPath(workDir, routeKey string) string {
	return filepath.Join(workDir, projectConfigDir, "route-state-"+routeKey+".counter")
}

func DefaultModelCatalogManifestPath() string {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(configDir, globalConfigDirName, "models.yaml")
}

func FallbackModelCatalogManifestPath() string {
	return filepath.Join(".config", globalConfigDirName, "models.yaml")
}

// Config is the top-level agent configuration.
type Config struct {
	// Providers is a map of named provider configurations.
	Providers map[string]ProviderConfig `yaml:"providers"`

	// Endpoints is the endpoint-first provider schema. Each entry is expanded
	// into an internal generated provider during finalization.
	Endpoints []EndpointConfig `yaml:"endpoints,omitempty"`

	// Routing configures default model-first resolution behavior.
	Routing RoutingConfig `yaml:"routing,omitempty"`

	// Backends is a map of named backend pool configurations.
	Backends map[string]BackendPoolConfig `yaml:"backends,omitempty"`

	// DefaultBackend is the name of the default backend pool. When set, it
	// takes precedence over Default for runs that do not name a provider
	// or backend explicitly.
	DefaultBackend string `yaml:"default_backend,omitempty"`

	// ModelCatalog configures the optional external manifest path.
	ModelCatalog ModelCatalogConfig `yaml:"model_catalog,omitempty"`

	Tools ToolsConfig `yaml:"tools,omitempty"`

	// Anchors enables anchored read output and the anchor_edit tool for CLI runs.
	Anchors bool `yaml:"anchors,omitempty"`

	// Skills configures progressive-disclosure SKILL.md discovery.
	Skills SkillsConfig `yaml:"skills,omitempty"`

	// Telemetry configures OTel export enablement and runtime-specific
	// pricing keyed by provider system and resolved model.
	Telemetry telemetry.Config `yaml:"telemetry,omitempty"`

	// Default is the name of the default provider. If empty, uses the first.
	Default string `yaml:"default"`

	// MaxIterations limits agent loop iterations.
	MaxIterations int `yaml:"max_iterations"`

	// ReasoningByteLimit is the maximum bytes of pure reasoning_content
	// allowed before the stream is aborted. Default is 256KB.
	// Set to 0 for unlimited (same pattern as max_iterations).
	ReasoningByteLimit int `yaml:"reasoning_byte_limit"`

	// CompactionPercent scales the effective context window used to trigger
	// automatic compaction. Range 1-100. 0 or absent = use default (95%).
	// The actual trigger threshold = context_window × percent/100 - reserve_tokens.
	CompactionPercent int `yaml:"compaction_percent,omitempty"`

	// SessionLogDir is where session logs are written.
	SessionLogDir string `yaml:"session_log_dir"`

	// Preset is the system prompt preset name.
	Preset string `yaml:"preset"`

	// ImportedFrom records the last import source for drift detection.
	ImportedFrom *ImportMetadata `yaml:"imported_from,omitempty"`

	// Legacy flat fields for backwards compatibility.
	LegacyProvider string `yaml:"provider,omitempty"`
	LegacyBaseURL  string `yaml:"base_url,omitempty"`
	LegacyAPIKey   string `yaml:"api_key,omitempty"`
	LegacyModel    string `yaml:"model,omitempty"`

	warnings       []string          `yaml:"-"`
	providerErrors map[string]string `yaml:"-"`
}

// Defaults returns a Config with sensible defaults.
func Defaults() Config {
	return Config{
		MaxIterations:      100,
		SessionLogDir:      DefaultSessionLogDir(),
		Preset:             "default",
		ReasoningByteLimit: agent.DefaultReasoningByteLimit,
	}
}

// Load reads configuration from .fizeau/config.yaml (project) and
// ~/.config/fizeau/config.yaml (global), with env var expansion.
// Project config overrides global config. If no config files exist,
// returns defaults.
func Load(workDir string) (*Config, error) {
	cfg := Defaults()

	// Try global config first, then project config (project wins)
	var paths []string
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, GlobalConfigPath(home))
	}
	paths = append(paths, ProjectConfigPath(workDir))

	for _, p := range paths {
		data, err := safefs.ReadFile(p)
		if err != nil {
			continue
		}
		expanded := expandEnvVars(string(data))
		if err := rejectLegacyProviderReasoningKeys([]byte(expanded)); err != nil {
			return nil, fmt.Errorf("config: parsing %s: %w", p, err)
		}
		if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
			return nil, fmt.Errorf("config: parsing %s: %w", p, err)
		}
	}

	// Migrate legacy flat format
	cfg.migrateLegacy()

	// Apply env var overrides to default provider
	cfg.applyEnvOverrides()

	if err := cfg.finalize(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// migrateLegacy converts old flat fields to a named provider.
func (c *Config) migrateLegacy() {
	if c.Providers != nil && len(c.Providers) > 0 {
		return // new format takes precedence
	}
	if c.LegacyProvider == "" && c.LegacyBaseURL == "" {
		return // nothing to migrate
	}

	provType := c.LegacyProvider
	if provType == "" {
		provType = inferProviderTypeFromBaseURL(c.LegacyBaseURL)
		if provType == "" {
			provType = "lmstudio"
		}
	}
	baseURL := c.LegacyBaseURL
	if baseURL == "" {
		baseURL = "http://localhost:1234/v1"
	}

	c.Providers = map[string]ProviderConfig{
		"default": {
			Type:    provType,
			BaseURL: baseURL,
			APIKey:  c.LegacyAPIKey,
			Model:   c.LegacyModel,
		},
	}
	if c.Default == "" {
		c.Default = "default"
	}
	c.LegacyProvider = ""
	c.LegacyBaseURL = ""
	c.LegacyAPIKey = ""
	c.LegacyModel = ""
}

// applyEnvOverrides applies AGENT_* env vars to the default provider.
func (c *Config) applyEnvOverrides() {
	if v := os.Getenv("FIZEAU_SKILLS_DIR"); v != "" {
		c.Skills.Dir = v
	}

	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig)
	}

	// Get or create default provider
	defName := c.defaultNameForEnvOverride()
	p := c.Providers[defName]
	changed := false

	if v := os.Getenv("FIZEAU_PROVIDER"); v != "" {
		p.Type = v
		changed = true
	}
	if v := os.Getenv("FIZEAU_BASE_URL"); v != "" {
		p.BaseURL = v
		changed = true
	}
	if v := os.Getenv("FIZEAU_API_KEY"); v != "" {
		p.APIKey = v
		changed = true
	}
	if v := os.Getenv("FIZEAU_MODEL"); v != "" {
		p.Model = v
		changed = true
	}

	// Sampling overrides forwarded by the benchmark matrix adapter.
	if v := os.Getenv("FIZEAU_TEMPERATURE"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			if p.Sampling == nil {
				p.Sampling = &SamplingProfile{}
			}
			p.Sampling.Temperature = &f
			changed = true
		}
	}
	if v := os.Getenv("FIZEAU_TOP_P"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			if p.Sampling == nil {
				p.Sampling = &SamplingProfile{}
			}
			p.Sampling.TopP = &f
			changed = true
		}
	}
	if v := os.Getenv("FIZEAU_TOP_K"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if p.Sampling == nil {
				p.Sampling = &SamplingProfile{}
			}
			p.Sampling.TopK = &n
			changed = true
		}
	}
	if v := os.Getenv("FIZEAU_MIN_P"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			if p.Sampling == nil {
				p.Sampling = &SamplingProfile{}
			}
			p.Sampling.MinP = &f
			changed = true
		}
	}

	if changed {
		if p.Type == "" {
			p.Type = inferProviderTypeFromBaseURL(p.BaseURL)
			if p.Type == "" {
				p.Type = "lmstudio"
			}
		}
		c.Providers[defName] = p
		if c.Default == "" {
			c.Default = defName
		}
	}
}

// DefaultName returns the name of the default provider.
func (c *Config) DefaultName() string {
	if c.Default != "" {
		return c.Default
	}
	// Return first provider name
	for name := range c.Providers {
		return name
	}
	return "default"
}

func (c *Config) defaultNameForEnvOverride() string {
	if c.Default != "" {
		return c.Default
	}
	if len(c.Providers) == 1 {
		for name := range c.Providers {
			return name
		}
	}
	return "default"
}

// ProviderNames returns configured provider names in stable order.
func (c *Config) ProviderNames() []string {
	if c.Providers == nil {
		return nil
	}
	// Put default first, then alphabetical
	var names []string
	defName := c.DefaultName()
	if _, ok := c.Providers[defName]; ok {
		names = append(names, defName)
	}
	sorted := make([]string, 0, len(c.Providers))
	for name := range c.Providers {
		if name != defName {
			sorted = append(sorted, name)
		}
	}
	// Simple sort
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	names = append(names, sorted...)
	return names
}

// BuildProvider creates a agent.Provider from a named provider config.
func (c *Config) BuildProvider(name string) (agent.Provider, error) {
	pc, ok := c.Providers[name]
	if !ok {
		return nil, fmt.Errorf("config: unknown provider %q", name)
	}
	if detail := c.ProviderError(name); detail != "" {
		return nil, fmt.Errorf("config: provider %q invalid: %s", name, detail)
	}
	return buildProviderFromConfig(pc)
}

// BuildTelemetry constructs the telemetry runtime from config.
// Pricing entries from the model catalog are seeded into RuntimePricing as
// fallback defaults; user-configured entries in fizeau.yaml take precedence.
func (c *Config) BuildTelemetry() telemetry.Telemetry {
	pricing := c.buildRuntimePricing()
	return telemetry.New(telemetry.Config{
		Enabled:        c.Telemetry.Enabled,
		Pricing:        pricing,
		TracerProvider: c.Telemetry.TracerProvider,
		MeterProvider:  c.Telemetry.MeterProvider,
		Shutdown:       c.Telemetry.Shutdown,
	})
}

// surfaceToProviderSystem maps a model catalog surface name to the provider
// system string used in telemetry.RuntimePricing.
func surfaceToProviderSystem(surface string) (string, bool) {
	switch surface {
	case string(modelcatalog.SurfaceAgentAnthropic):
		return "anthropic", true
	case string(modelcatalog.SurfaceAgentOpenAI):
		return "openai", true
	default:
		return "", false
	}
}

// buildRuntimePricing constructs a RuntimePricing map seeded from catalog/static
// pricing as defaults, then overlaid with any user-configured entries.
func (c *Config) buildRuntimePricing() telemetry.RuntimePricing {
	pricing := make(telemetry.RuntimePricing)

	// Seed from the model catalog. Prefer the catalog loaded per user config;
	// fall back to DefaultPricing from the static table.
	cat, err := c.LoadModelCatalog()
	if err == nil {
		seedFromCatalog(pricing, cat)
	} else {
		seedFromDefaultPricing(pricing)
	}

	// Overlay user-configured pricing — user config always wins.
	for providerSystem, models := range c.Telemetry.Pricing {
		if _, exists := pricing[providerSystem]; !exists {
			pricing[providerSystem] = make(map[string]telemetry.Cost)
		}
		for model, cost := range models {
			pricing[providerSystem][model] = cost
		}
	}

	if len(pricing) == 0 {
		return nil
	}
	return pricing
}

// seedFromCatalog populates dst with per-model pricing from the catalog for the
// agent.anthropic and agent.openai surfaces. Only entries not already present
// in dst are written (caller overlays user config afterward).
func seedFromCatalog(dst telemetry.RuntimePricing, cat *modelcatalog.Catalog) {
	catalogPricing := cat.PricingFor()

	surfaces := []struct {
		surface        modelcatalog.Surface
		providerSystem string
	}{
		{modelcatalog.SurfaceAgentAnthropic, "anthropic"},
		{modelcatalog.SurfaceAgentOpenAI, "openai"},
	}

	for _, s := range surfaces {
		models := cat.AllConcreteModels(s.surface)
		for concreteModel := range models {
			p, ok := catalogPricing[concreteModel]
			if !ok {
				continue
			}
			if _, exists := dst[s.providerSystem]; !exists {
				dst[s.providerSystem] = make(map[string]telemetry.Cost)
			}
			if _, exists := dst[s.providerSystem][concreteModel]; !exists {
				dst[s.providerSystem][concreteModel] = telemetry.Cost{
					InputPerMTok:   p.InputPerMTok,
					OutputPerMTok:  p.OutputPerMTok,
					CacheReadPerM:  p.CacheReadPerM,
					CacheWritePerM: p.CacheWritePerM,
					Currency:       "USD",
					PricingRef:     s.providerSystem + "/" + concreteModel,
				}
			}
		}
	}
}

// seedFromDefaultPricing populates dst with entries from the static
// DefaultPricing table using well-known model ID prefixes to infer the
// provider system.
func seedFromDefaultPricing(dst telemetry.RuntimePricing) {
	for modelID, p := range agent.DefaultPricing {
		providerSystem := defaultPricingProviderSystem(modelID)
		if providerSystem == "" {
			continue
		}
		if _, exists := dst[providerSystem]; !exists {
			dst[providerSystem] = make(map[string]telemetry.Cost)
		}
		if _, exists := dst[providerSystem][modelID]; !exists {
			dst[providerSystem][modelID] = telemetry.Cost{
				InputPerMTok:  p.InputPerMTok,
				OutputPerMTok: p.OutputPerMTok,
				Currency:      "USD",
				PricingRef:    providerSystem + "/" + modelID,
			}
		}
	}
}

// defaultPricingProviderSystem infers the provider system for a model ID from
// the static DefaultPricing table using well-known model ID prefixes.
func defaultPricingProviderSystem(modelID string) string {
	switch {
	case strings.HasPrefix(modelID, "claude-"):
		return "anthropic"
	case strings.HasPrefix(modelID, "gpt-"), strings.HasPrefix(modelID, "o3"), strings.HasPrefix(modelID, "o1"):
		return "openai"
	default:
		return ""
	}
}

// ResolveProviderConfig applies per-run overrides to a named provider config.
func (c *Config) ResolveProviderConfig(name string, overrides ProviderOverrides) (ProviderConfig, *modelcatalog.ResolvedTarget, error) {
	pc, ok := c.Providers[name]
	if !ok {
		return ProviderConfig{}, nil, fmt.Errorf("config: unknown provider %q", name)
	}
	if detail := c.ProviderError(name); detail != "" {
		return ProviderConfig{}, nil, fmt.Errorf("config: provider %q invalid: %s", name, detail)
	}

	if overrides.Model != "" {
		pc.Model = overrides.Model
	}

	return pc, nil, nil
}

// BuildProviderWithOverrides builds a provider after applying per-run overrides.
func (c *Config) BuildProviderWithOverrides(name string, overrides ProviderOverrides) (agent.Provider, ProviderConfig, *modelcatalog.ResolvedTarget, error) {
	pc, resolved, err := c.ResolveProviderConfig(name, overrides)
	if err != nil {
		return nil, ProviderConfig{}, nil, err
	}

	p, err := buildProviderFromConfig(pc)
	if err != nil {
		return nil, ProviderConfig{}, nil, err
	}

	return p, pc, resolved, nil
}

// DefaultProvider creates the default provider.
func (c *Config) DefaultProvider() (agent.Provider, error) {
	return c.BuildProvider(c.DefaultName())
}

// GetProvider returns the ProviderConfig for a named provider.
func (c *Config) GetProvider(name string) (ProviderConfig, bool) {
	pc, ok := c.Providers[name]
	return pc, ok
}

// ProviderIncludeByDefault returns the effective default-routing inclusion
// setting for a configured provider. A user-configured pointer wins; otherwise
// the catalog provider default is used when available. Pay-per-token providers
// also require routing.allow_metered to be true before they can participate in
// unpinned automatic routing.
func (c *Config) ProviderIncludeByDefault(name string) bool {
	if c == nil {
		return false
	}
	pc, ok := c.Providers[name]
	if !ok {
		return false
	}
	includeByDefault := false
	if pc.IncludeByDefault != nil {
		includeByDefault = *pc.IncludeByDefault
	} else if provider, ok := c.catalogProviderForConfig(name, pc); ok {
		includeByDefault = provider.IncludeByDefault
	} else {
		switch c.providerBilling(pc) {
		case modelcatalog.BillingModelFixed, modelcatalog.BillingModelSubscription:
			includeByDefault = true
		case modelcatalog.BillingModelPerToken:
			includeByDefault = false
		default:
			includeByDefault = false
		}
	}
	if c.providerBilling(pc) == modelcatalog.BillingModelPerToken {
		return includeByDefault && c.Routing.AllowMetered
	}
	return includeByDefault
}

// ProviderBilling returns the effective billing model for a configured
// provider: explicit user config, catalog provider metadata, then built-in
// provider/harness billing tables.
func (c *Config) ProviderBilling(name string) modelcatalog.BillingModel {
	if c == nil {
		return modelcatalog.BillingModelUnknown
	}
	pc, ok := c.Providers[name]
	if !ok {
		return modelcatalog.BillingModelUnknown
	}
	return c.providerBilling(pc)
}

// GetBackend returns the BackendPoolConfig for a named backend pool.
func (c *Config) GetBackend(name string) (BackendPoolConfig, bool) {
	bc, ok := c.Backends[name]
	return bc, ok
}

// BackendNames returns configured backend pool names in stable alphabetical order.
func (c *Config) BackendNames() []string {
	if c.Backends == nil {
		return nil
	}
	names := make([]string, 0, len(c.Backends))
	for name := range c.Backends {
		names = append(names, name)
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return names
}

// Warnings returns config-load warnings that the CLI may surface.
func (c *Config) Warnings() []string {
	if len(c.warnings) == 0 {
		return nil
	}
	out := make([]string, len(c.warnings))
	copy(out, c.warnings)
	return out
}

// ProviderError returns the provider-scoped config error recorded during load,
// if any. Provider-scoped errors do not make the whole config unloadable.
func (c *Config) ProviderError(name string) string {
	if c == nil || c.providerErrors == nil {
		return ""
	}
	return c.providerErrors[name]
}

func (c *Config) markProviderError(name, detail string) {
	if c.providerErrors == nil {
		c.providerErrors = make(map[string]string)
	}
	c.providerErrors[name] = detail
	c.addWarning(fmt.Sprintf("config: provider %q ignored: %s", name, detail))
}

func (c *Config) addWarning(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	c.warnings = append(c.warnings, msg)
}

// selectProviderIndex returns the provider list index to use for a backend pool
// given the strategy and a rotation counter.
//
// Supported strategies:
//   - "first-available" (default): always index 0
//   - "round-robin": counter % len(providers)
func selectProviderIndex(strategy string, counter, numProviders int) int {
	if numProviders <= 0 {
		return 0
	}
	if strategy == "round-robin" {
		return counter % numProviders
	}
	// first-available and any unknown strategy
	return 0
}

// ResolveBackend resolves a named backend pool to a concrete provider and model.
//
// counter is the rotation index used for round-robin selection; it should be
// the number of prior requests against this backend pool. Callers that want
// stateless first-available behavior can always pass 0.
//
// Concrete model selection is overrides.Model, then the backend model, then
// the provider's configured default model.
func (c *Config) ResolveBackend(name string, counter int, overrides ProviderOverrides) (agent.Provider, ProviderConfig, *modelcatalog.ResolvedTarget, error) {
	bc, ok := c.Backends[name]
	if !ok {
		return nil, ProviderConfig{}, nil, fmt.Errorf("config: unknown backend pool %q", name)
	}
	if len(bc.Providers) == 0 {
		return nil, ProviderConfig{}, nil, fmt.Errorf("config: backend pool %q has no providers", name)
	}

	idx := selectProviderIndex(bc.Strategy, counter, len(bc.Providers))
	providerName := bc.Providers[idx]

	effectiveOverrides := overrides
	if effectiveOverrides.Model == "" && bc.Model != "" {
		effectiveOverrides.Model = bc.Model
	}

	p, pc, resolved, err := c.BuildProviderWithOverrides(providerName, effectiveOverrides)
	if err != nil {
		return nil, ProviderConfig{}, nil, fmt.Errorf("config: backend pool %q: %w", name, err)
	}

	return p, pc, resolved, nil
}

// buildProviderFromConfig is the config-time factory. Per agent-8e4eb44c
// the per-type switch is gone — both this and service_native_provider's
// buildNativeProvider go through registry.Lookup. Adding a new
// provider type is one Register() call in the new package.
func buildProviderFromConfig(pc ProviderConfig) (agent.Provider, error) {
	pc = normalizeProviderConfig(pc)
	d, ok := provregistry.Lookup(pc.Type)
	if !ok {
		return nil, fmt.Errorf("config: unknown provider type %q", pc.Type)
	}
	return d.Factory(provregistry.Inputs{
		ProviderName:       pc.Type,
		BaseURL:            pc.BaseURL,
		APIKey:             pc.APIKey,
		Model:              pc.Model,
		ModelPattern:       pc.ModelPattern,
		KnownModels:        openAIKnownModels(),
		Headers:            pc.Headers,
		Reasoning:          pc.Reasoning,
		ModelReasoningWire: modelReasoningWireMap()[string(modelcatalog.SurfaceAgentOpenAI)],
	}), nil
}

// LookupModelLimits queries the concrete provider package for provider-owned
// model limits. Unknown or unsupported providers return zero values.
func LookupModelLimits(ctx context.Context, pc ProviderConfig, model string) limits.ModelLimits {
	pc = normalizeProviderConfig(pc)
	switch pc.Type {
	case "openrouter":
		return openrouter.LookupModelLimits(ctx, pc.BaseURL, pc.APIKey, pc.Headers, model)
	case "lmstudio":
		return lmstudio.LookupModelLimits(ctx, pc.BaseURL, model)
	case "omlx":
		return omlx.LookupModelLimits(ctx, pc.BaseURL, model)
	default:
		return limits.ModelLimits{}
	}
}

func openAIKnownModels() map[string]string {
	if cat, err := modelcatalog.Default(); err == nil {
		return cat.AllConcreteModels(modelcatalog.SurfaceAgentOpenAI)
	}
	return nil
}

// modelReasoningWireMap returns a surface-system → surface-model-ID →
// reasoning_wire map sourced from the embedded catalog. Models without an
// explicit reasoning_wire field are omitted (the provider treats absence as
// the "provider" default).
//
// Keying by surface ID (e.g., "qwen/qwen3.6-27b") rather than catalog ID
// ("qwen3.6-27b") fixes the lookup mismatch: providers query by the model
// string they actually send on the wire, which is the surface ID, not the
// catalog key.
func modelReasoningWireMap() map[string]map[string]string {
	cat, err := modelcatalog.Default()
	if err != nil {
		return nil
	}
	all := cat.AllModels()
	if len(all) == 0 {
		return nil
	}
	out := make(map[string]map[string]string)
	for _, entry := range all {
		if entry.ReasoningWire == "" {
			continue
		}
		for surface, surfaceID := range entry.Surfaces {
			if out[surface] == nil {
				out[surface] = make(map[string]string)
			}
			out[surface][surfaceID] = entry.ReasoningWire
		}
	}
	return out
}

func rejectLegacyProviderReasoningKeys(data []byte) error {
	var raw struct {
		Providers map[string]map[string]any `yaml:"providers"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return err
	}
	for name, provider := range raw.Providers {
		if _, ok := provider["flavor"]; ok {
			return fmt.Errorf("provider %q: flavor is no longer supported; use a concrete provider type", name)
		}
		for _, key := range []string{"thinking" + "_level", "thinking" + "_budget"} {
			if _, ok := provider[key]; ok {
				return fmt.Errorf("provider %q: use reasoning instead of %s", name, key)
			}
		}
	}
	return nil
}

func (c *Config) finalize() error {
	c.warnings = nil
	c.providerErrors = nil

	if err := c.expandEndpointProviders(); err != nil {
		return err
	}

	for name, pc := range c.Providers {
		normalized := normalizeProviderConfig(pc)
		c.Providers[name] = normalized
	}

	c.validateProviders()

	if c.CompactionPercent != 0 && (c.CompactionPercent < 1 || c.CompactionPercent > 100) {
		return fmt.Errorf("config: compaction_percent must be 1-100, got %d", c.CompactionPercent)
	}

	return nil
}

func (c *Config) expandEndpointProviders() error {
	if len(c.Endpoints) == 0 {
		return nil
	}
	if c.Providers == nil {
		c.Providers = make(map[string]ProviderConfig, len(c.Endpoints))
	}
	firstGenerated := ""
	used := make(map[string]bool, len(c.Providers)+len(c.Endpoints))
	for name := range c.Providers {
		used[name] = true
	}
	for i, endpoint := range c.Endpoints {
		pc, name, err := providerConfigFromEndpoint(endpoint, i+1)
		if err != nil {
			c.addWarning(err.Error())
			continue
		}
		name = uniqueEndpointProviderName(name, used)
		used[name] = true
		c.Providers[name] = pc
		if firstGenerated == "" {
			firstGenerated = name
		}
	}
	if c.Default == "" && firstGenerated != "" {
		c.Default = firstGenerated
	}
	return nil
}

func providerConfigFromEndpoint(endpoint EndpointConfig, ordinal int) (ProviderConfig, string, error) {
	providerType := strings.ToLower(strings.TrimSpace(endpoint.Type))
	if providerType == "" {
		providerType = inferProviderTypeFromBaseURL(endpoint.BaseURL)
	}
	if providerType == "" {
		return ProviderConfig{}, "", fmt.Errorf("config: endpoint %d: type is required when base_url does not identify a provider", ordinal)
	}
	baseURL, err := endpointBaseURL(endpoint, providerType)
	if err != nil {
		return ProviderConfig{}, "", fmt.Errorf("config: endpoint %d: %w", ordinal, err)
	}
	name := strings.TrimSpace(endpoint.Name)
	if name == "" {
		name = generatedEndpointProviderName(endpoint, providerType, baseURL, ordinal)
	}
	return ProviderConfig{
		Type:           providerType,
		BaseURL:        baseURL,
		ServerInstance: serverinstance.Normalize(baseURL, endpoint.ServerInstance),
		Endpoints: []ProviderEndpoint{{
			Name:           "default",
			BaseURL:        baseURL,
			ServerInstance: serverinstance.Normalize(baseURL, endpoint.ServerInstance),
		}},
		APIKey:    endpoint.APIKey,
		Headers:   endpoint.Headers,
		Reasoning: endpoint.Reasoning,
	}, name, nil
}

func endpointBaseURL(endpoint EndpointConfig, providerType string) (string, error) {
	if baseURL := strings.TrimSpace(endpoint.BaseURL); baseURL != "" {
		return baseURL, nil
	}
	if providerType == "openrouter" {
		return openrouter.DefaultBaseURL, nil
	}
	host := strings.TrimSpace(endpoint.Host)
	if host == "" {
		return "", fmt.Errorf("host or base_url is required")
	}
	port := endpoint.Port
	if port == 0 {
		port = defaultEndpointPort(providerType)
	}
	if port == 0 {
		return "", fmt.Errorf("port is required for provider type %q", providerType)
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return strings.TrimRight(fmt.Sprintf("%s:%d", strings.TrimRight(host, "/"), port), "/") + "/v1", nil
	}
	return fmt.Sprintf("http://%s:%d/v1", host, port), nil
}

func defaultEndpointPort(providerType string) int {
	switch providerType {
	case "lmstudio":
		return 1234
	case "llama-server":
		return 8080
	case "ds4":
		return 8000
	case "omlx":
		return 1235
	case "lucebox":
		return 1236
	case "vllm":
		return 8000
	case "rapid-mlx":
		return 8000
	case "ollama":
		return 11434
	default:
		return 0
	}
}

func generatedEndpointProviderName(endpoint EndpointConfig, providerType, baseURL string, ordinal int) string {
	host := strings.TrimSpace(endpoint.Host)
	if host == "" {
		host = strings.TrimSpace(baseURL)
	}
	host = strings.NewReplacer("http://", "", "https://", "", "/v1", "", "/", "-", ":", "-").Replace(host)
	if host == "" {
		return fmt.Sprintf("%s-%d", providerType, ordinal)
	}
	if endpoint.Port > 0 {
		return fmt.Sprintf("%s-%s-%d", providerType, host, endpoint.Port)
	}
	return fmt.Sprintf("%s-%s", providerType, host)
}

func uniqueEndpointProviderName(name string, used map[string]bool) string {
	if !used[name] {
		return name
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", name, i)
		if !used[candidate] {
			return candidate
		}
	}
}

func normalizeProviderConfig(pc ProviderConfig) ProviderConfig {
	pc.Type = strings.ToLower(strings.TrimSpace(pc.Type))
	pc.BaseURL = strings.TrimSpace(pc.BaseURL)
	pc.Billing = strings.ToLower(strings.TrimSpace(pc.Billing))
	pc.ServerInstance = serverinstance.Normalize(pc.BaseURL, pc.ServerInstance)
	for i := range pc.Endpoints {
		pc.Endpoints[i].Name = strings.TrimSpace(pc.Endpoints[i].Name)
		pc.Endpoints[i].BaseURL = strings.TrimSpace(pc.Endpoints[i].BaseURL)
		pc.Endpoints[i].ServerInstance = serverinstance.Normalize(pc.Endpoints[i].BaseURL, pc.Endpoints[i].ServerInstance)
	}
	if pc.BaseURL == "" && len(pc.Endpoints) > 0 {
		pc.BaseURL = pc.Endpoints[0].BaseURL
	}
	if pc.Type == "" {
		pc.Type = inferProviderTypeFromBaseURL(pc.BaseURL)
	}
	switch pc.Type {
	case "openrouter":
		if pc.BaseURL == "" {
			pc.BaseURL = openrouter.DefaultBaseURL
		}
	case "openai":
		if pc.BaseURL == "" {
			pc.BaseURL = "https://api.openai.com/v1"
		}
	case "lmstudio":
		if pc.BaseURL == "" {
			pc.BaseURL = lmstudio.DefaultBaseURL
		}
	case "llama-server":
		if pc.BaseURL == "" {
			pc.BaseURL = llamaserver.DefaultBaseURL
		}
	case "ds4":
		if pc.BaseURL == "" {
			pc.BaseURL = ds4.DefaultBaseURL
		}
	case "omlx":
		if pc.BaseURL == "" {
			pc.BaseURL = omlx.DefaultBaseURL
		}
	case "lucebox":
		if pc.BaseURL == "" {
			pc.BaseURL = lucebox.DefaultBaseURL
		}
	case "vllm":
		if pc.BaseURL == "" {
			pc.BaseURL = vllm.DefaultBaseURL
		}
	case "rapid-mlx":
		if pc.BaseURL == "" {
			pc.BaseURL = rapidmlx.DefaultBaseURL
		}
	case "ollama":
		if pc.BaseURL == "" {
			pc.BaseURL = ollama.DefaultBaseURL
		}
	}
	if pc.BaseURL != "" && len(pc.Endpoints) == 0 && providerUsesEndpoint(pc.Type) {
		pc.Endpoints = []ProviderEndpoint{{Name: "default", BaseURL: pc.BaseURL, ServerInstance: pc.ServerInstance}}
	}
	if pc.ServerInstance == "" {
		pc.ServerInstance = serverinstance.FromBaseURL(pc.BaseURL)
	}
	if len(pc.Endpoints) > 0 {
		for i := range pc.Endpoints {
			if pc.Endpoints[i].ServerInstance == "" {
				pc.Endpoints[i].ServerInstance = serverinstance.FromBaseURL(pc.Endpoints[i].BaseURL)
			}
		}
	}
	return pc
}

func inferProviderTypeFromBaseURL(baseURL string) string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return ""
	}
	low := strings.ToLower(baseURL)
	switch {
	case strings.Contains(low, "openrouter.ai"):
		return "openrouter"
	case strings.Contains(low, "openai.com"):
		return "openai"
	case strings.Contains(low, "minimaxi.chat"):
		return "minimax"
	case strings.Contains(low, "dashscope.aliyuncs.com"):
		return "qwen"
	case strings.Contains(low, "z.ai"):
		return "zai"
	case strings.Contains(low, ":11434"):
		return "ollama"
	case strings.Contains(low, ":1234"):
		return "lmstudio"
	case strings.Contains(low, ":1235"):
		return "omlx"
	case strings.Contains(low, ":1236"):
		return "lucebox"
	case strings.Contains(low, ":8000"):
		return "vllm"
	default:
		return ""
	}
}

func providerUsesEndpoint(providerType string) bool {
	switch providerType {
	case "openai", "openrouter", "lmstudio", "llama-server", "ds4", "omlx", "lucebox", "vllm", "rapid-mlx", "ollama", "minimax", "qwen", "zai":
		return true
	default:
		return false
	}
}

// LoadModelCatalog loads the shared model catalog using the configured manifest override path.
func (c *Config) LoadModelCatalog() (*modelcatalog.Catalog, error) {
	manifestPath := c.ModelCatalog.Manifest
	if strings.TrimSpace(manifestPath) == "" {
		manifestPath = DefaultModelCatalogManifestPath()
	}
	return modelcatalog.Load(modelcatalog.LoadOptions{
		ManifestPath: manifestPath,
	})
}

func (c *Config) providerBilling(pc ProviderConfig) modelcatalog.BillingModel {
	if billing := modelcatalog.BillingModel(strings.TrimSpace(pc.Billing)); billing != modelcatalog.BillingModelUnknown {
		return billing
	}
	if provider, ok := c.catalogProviderForConfig("", pc); ok && provider.Billing != modelcatalog.BillingModelUnknown {
		return provider.Billing
	}
	if billing := modelcatalog.BillingForProviderSystem(pc.Type); billing != modelcatalog.BillingModelUnknown {
		return billing
	}
	return modelcatalog.BillingForHarness(pc.Type)
}

func (c *Config) catalogProviderForConfig(name string, pc ProviderConfig) (modelcatalog.Provider, bool) {
	if c == nil {
		return modelcatalog.Provider{}, false
	}
	cat, err := c.LoadModelCatalog()
	if err != nil || cat == nil {
		return modelcatalog.Provider{}, false
	}
	name = strings.ToLower(strings.TrimSpace(name))
	providerType := strings.ToLower(strings.TrimSpace(pc.Type))
	for _, provider := range cat.Providers() {
		catalogName := strings.ToLower(strings.TrimSpace(provider.Name))
		catalogType := strings.ToLower(strings.TrimSpace(provider.Type))
		if name != "" && catalogName == name {
			return provider, true
		}
		if providerType != "" && (catalogType == providerType || catalogName == providerType) {
			return provider, true
		}
	}
	return modelcatalog.Provider{}, false
}

func validBillingModel(billing string) bool {
	switch modelcatalog.BillingModel(strings.TrimSpace(billing)) {
	case modelcatalog.BillingModelFixed, modelcatalog.BillingModelPerToken, modelcatalog.BillingModelSubscription:
		return true
	default:
		return false
	}
}

// ProviderImplicitGenerationConfig reports whether the inference server
// behind the given provider type auto-applies the model's HuggingFace
// generation_config.json when the request omits sampler fields. The CLI
// uses this to tone the ADR-007 §7 catalog-stale nudge — vLLM users with
// no catalog profile aren't decoding greedy, they're getting model-card
// defaults; everyone else is in the loop-bug regime.
//
// The single source of truth is each provider package's
// ProtocolCapabilities; this function exists because cmd/fiz cannot
// import provider packages directly.
func ProviderImplicitGenerationConfig(providerType string) bool {
	switch providerType {
	case "vllm":
		return vllm.ProtocolCapabilities.ImplicitGenerationConfig
	default:
		return false
	}
}

// envVarPattern matches ${VAR_NAME} patterns.
var envVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnvVars replaces ${VAR} patterns with environment variable values.
func expandEnvVars(s string) string {
	return envVarPattern.ReplaceAllStringFunc(s, func(match string) string {
		varName := strings.TrimSuffix(strings.TrimPrefix(match, "${"), "}")
		if val, ok := os.LookupEnv(varName); ok {
			return val
		}
		return match // leave unexpanded if not set
	})
}

// Save serializes the config to YAML bytes.
func (c *Config) Save() ([]byte, error) {
	// #nosec G117 -- config persistence intentionally serializes configured credentials.
	return yaml.Marshal(c)
}

// Save is a package-level alias for Config.Save.
func Save(cfg *Config) ([]byte, error) {
	return cfg.Save()
}

// SaveToFile writes the config to a YAML file.
func SaveToFile(path string, cfg *Config) error {
	data, err := cfg.Save()
	if err != nil {
		return fmt.Errorf("config: marshaling: %w", err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("config: writing %s: %w", path, err)
	}
	return nil
}

// validateProviders records provider-scoped errors without rejecting the whole
// config. A single broken provider must not prevent status, routing, or other
// healthy providers from working.
func (c *Config) validateProviders() {
	if len(c.Providers) == 0 {
		return
	}
	for name, pc := range c.Providers {
		if pc.Type == "openai-compat" {
			c.markProviderError(name, "type openai-compat is no longer supported; use openai, openrouter, lmstudio, llama-server, omlx, rapid-mlx, or ollama")
			continue
		}
		if pc.Billing != "" && !validBillingModel(pc.Billing) {
			c.markProviderError(name, fmt.Sprintf("invalid billing %q (must be one of fixed, per_token, subscription)", pc.Billing))
			continue
		}
		if pc.Billing == "" && c.providerBilling(pc) == modelcatalog.BillingModelUnknown {
			c.markProviderError(name, fmt.Sprintf("provider %q: type %q is not catalog-known; declare billing field explicitly (per_token | subscription | fixed)", name, pc.Type))
			continue
		}
		if _, ok := provregistry.Lookup(pc.Type); !ok {
			continue
		}
		if providerUsesEndpoint(pc.Type) {
			for i, endpoint := range pc.Endpoints {
				if endpoint.BaseURL == "" {
					c.markProviderError(name, fmt.Sprintf("endpoint %d: base_url is required", i+1))
					break
				}
			}
		}
		if (pc.Type == "openai" || pc.Type == "openrouter" || pc.Type == "anthropic") && pc.APIKey == "" {
			c.markProviderError(name, fmt.Sprintf("type %s: api_key is required", pc.Type))
			continue
		}
	}
}
