package modelregistry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/discoverycache"
	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/providermodel"
	"github.com/easel/fizeau/internal/runtimesignals"
)

func TestAssembleFixtureIncludesDiscoveredProviderModels(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	writeDiscoveryFixture(t, cache, "openrouter", capturedAt, []string{"gpt-5.5", "claude-opus-4.5"})
	writeDiscoveryFixture(t, cache, "sindri-llamacpp", capturedAt, []string{"llama3-70b"})
	writeDiscoveryFixture(t, cache, "vidar-ds4", capturedAt, []string{"deepseek-v4-flash", "gpt-5.4-mini"})

	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"openrouter":      {Type: "openrouter", Billing: string(modelcatalog.BillingModelFixed)},
		"sindri-llamacpp": {Type: "sindri-llamacpp", Billing: string(modelcatalog.BillingModelFixed)},
		"vidar-ds4":       {Type: "vidar-ds4", Billing: string(modelcatalog.BillingModelFixed)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("Assemble() error = %v", err)
	}

	got := map[string]bool{}
	for _, model := range snapshot.Models {
		got[model.Provider+"/"+model.ID] = true
	}
	want := []string{
		"openrouter/gpt-5.5",
		"openrouter/claude-opus-4.5",
		"sindri-llamacpp/llama3-70b",
		"vidar-ds4/deepseek-v4-flash",
		"vidar-ds4/gpt-5.4-mini",
	}
	if len(got) != len(want) {
		t.Fatalf("Assemble() returned %d models, want %d: %#v", len(got), len(want), got)
	}
	for _, key := range want {
		if !got[key] {
			t.Fatalf("Assemble() missing discovered pair %s; got %#v", key, got)
		}
	}
}

func TestAssembleSuppressesCatalogOnlyModels(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	writeDiscoveryFixture(t, cache, "openrouter", time.Now().UTC(), []string{"gpt-5.5"})
	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"openrouter": {Type: "openrouter", Billing: string(modelcatalog.BillingModelFixed)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("Assemble() error = %v", err)
	}
	for _, model := range snapshot.Models {
		if model.ID == "catalog-only-model" {
			t.Fatalf("catalog-only model appeared in snapshot: %#v", model)
		}
	}
	if len(snapshot.Models) != 1 {
		t.Fatalf("Assemble() returned %d models, want exactly discovered model", len(snapshot.Models))
	}
}

func TestAssembleSnapshotIncludesRuntimeQuotaAndLatency(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	writeDiscoveryFixture(t, cache, "openrouter", capturedAt, []string{"gpt-5.5"})
	remaining := 42
	requireRuntimeSignal(t, cache, runtimesignals.Signal{
		Provider:         "openrouter",
		Status:           runtimesignals.StatusAvailable,
		QuotaRemaining:   &remaining,
		RecentP50Latency: 75 * time.Millisecond,
		RecordedAt:       capturedAt.Add(2 * time.Minute),
	})

	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"openrouter": {Type: "openrouter", Billing: string(modelcatalog.BillingModelFixed)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("Assemble() error = %v", err)
	}
	if len(snapshot.Models) != 1 {
		t.Fatalf("Assemble() returned %d models, want 1", len(snapshot.Models))
	}
	model := snapshot.Models[0]
	if model.QuotaRemaining == nil {
		t.Fatalf("QuotaRemaining = nil, want populated runtime quota: %#v", model)
	}
	if got := *model.QuotaRemaining; got != 42 {
		t.Fatalf("QuotaRemaining = %d, want 42", got)
	}
	if model.RecentP50Latency != 75*time.Millisecond {
		t.Fatalf("RecentP50Latency = %v, want 75ms", model.RecentP50Latency)
	}
}

func TestAssembleSnapshotFreshnessFields(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 10, 30, 0, 0, time.UTC)
	writeDiscoveryFixture(t, cache, "codex-subscription", capturedAt, []string{"gpt-5.5", "gpt-5.4-mini"})

	healthRecorded := capturedAt.Add(12 * time.Minute)
	remaining := 11
	requireRuntimeSignal(t, cache, runtimesignals.Signal{
		Provider:         "codex-subscription",
		Status:           runtimesignals.StatusDegraded,
		QuotaRemaining:   &remaining,
		RecentP50Latency: 120 * time.Millisecond,
		RecordedAt:       healthRecorded,
	})

	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"codex-subscription": {Type: "codex", Billing: string(modelcatalog.BillingModelSubscription)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("Assemble() error = %v", err)
	}
	if len(snapshot.Models) != 2 {
		t.Fatalf("Assemble() returned %d models, want 2", len(snapshot.Models))
	}
	byID := map[string]KnownModel{}
	for _, model := range snapshot.Models {
		byID[model.ID] = model
	}
	row := byID["gpt-5.5"]
	if row.DiscoveredVia != SourceHarnessPTY {
		t.Fatalf("DiscoveredVia = %q, want harness_pty", row.DiscoveredVia)
	}
	if !row.DiscoveredAt.Equal(capturedAt) {
		t.Fatalf("DiscoveredAt = %v, want %v", row.DiscoveredAt, capturedAt)
	}
	if !row.HealthFreshnessAt.Equal(healthRecorded) {
		t.Fatalf("HealthFreshnessAt = %v, want %v", row.HealthFreshnessAt, healthRecorded)
	}
	if row.HealthFreshnessSource != "runtime" {
		t.Fatalf("HealthFreshnessSource = %q, want runtime", row.HealthFreshnessSource)
	}
	if !row.QuotaFreshnessAt.Equal(healthRecorded) {
		t.Fatalf("QuotaFreshnessAt = %v, want %v", row.QuotaFreshnessAt, healthRecorded)
	}
	if row.QuotaFreshnessSource != "runtime" {
		t.Fatalf("QuotaFreshnessSource = %q, want runtime", row.QuotaFreshnessSource)
	}
}

func TestAssembleSnapshotEffectiveCostAndActualCashSpend(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 11, 30, 0, 0, time.UTC)
	writeDiscoveryFixture(t, cache, "codex-subscription", capturedAt, []string{"gpt-5.5", "gpt-5.4-mini"})
	writeDiscoveryFixture(t, cache, "openrouter", capturedAt, []string{"gpt-5.5"})

	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"codex-subscription": {Type: "codex", Billing: string(modelcatalog.BillingModelSubscription)},
		"openrouter":         {Type: "openrouter", Billing: string(modelcatalog.BillingModelPerToken)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("Assemble() error = %v", err)
	}
	var subscription, lowerTier, metered *KnownModel
	for i := range snapshot.Models {
		switch {
		case snapshot.Models[i].Provider == "codex-subscription" && snapshot.Models[i].ID == "gpt-5.5":
			subscription = &snapshot.Models[i]
		case snapshot.Models[i].Provider == "codex-subscription" && snapshot.Models[i].ID == "gpt-5.4-mini":
			lowerTier = &snapshot.Models[i]
		case snapshot.Models[i].Provider == "openrouter" && snapshot.Models[i].ID == "gpt-5.5":
			metered = &snapshot.Models[i]
		}
	}
	if subscription == nil || lowerTier == nil || metered == nil {
		t.Fatalf("missing expected rows: subscription=%#v lowerTier=%#v metered=%#v", subscription, lowerTier, metered)
	}
	if subscription.ActualCashSpend {
		t.Fatalf("subscription.ActualCashSpend = true, want false")
	}
	if subscription.EffectiveCostSource != "subscription_shadow" {
		t.Fatalf("subscription.EffectiveCostSource = %q, want subscription_shadow", subscription.EffectiveCostSource)
	}
	if subscription.EffectiveCost <= lowerTier.EffectiveCost {
		t.Fatalf("subscription.EffectiveCost = %v, want > lower-tier %v", subscription.EffectiveCost, lowerTier.EffectiveCost)
	}
	if lowerTier.ActualCashSpend {
		t.Fatalf("lowerTier.ActualCashSpend = true, want false")
	}
	if metered.Billing != modelcatalog.BillingModelPerToken {
		t.Fatalf("metered.Billing = %q, want per_token", metered.Billing)
	}
	if !metered.ActualCashSpend {
		t.Fatalf("metered.ActualCashSpend = false, want true")
	}
	if metered.EffectiveCostSource != "catalog" {
		t.Fatalf("metered.EffectiveCostSource = %q, want catalog", metered.EffectiveCostSource)
	}
}

func TestAssemblePreservesDistinctEndpointRowsForSameModel(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 11, 0, 0, 0, time.UTC)
	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"studio": {
			Type: "lmstudio",
			Endpoints: []providermodel.ProviderEndpoint{
				{
					Name:           "vidar",
					BaseURL:        "http://vidar:1234/v1",
					ServerInstance: "vidar:1234",
				},
				{
					Name:           "bragi",
					BaseURL:        "http://bragi:1234/v1",
					ServerInstance: "bragi:1234",
				},
			},
		},
	}}
	cat := loadTestCatalog(t)
	fixtureModels := []string{"qwen3.5-27b"}
	for _, endpoint := range cfg.Providers["studio"].Endpoints {
		writeDiscoveryFixture(t, cache, endpointSourceName("studio", endpoint.Name, endpoint.BaseURL, endpoint.ServerInstance), capturedAt, fixtureModels)
	}

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("AssembleWithOptions() error = %v", err)
	}
	var rows []KnownModel
	for _, model := range snapshot.Models {
		if model.Provider == "studio" && model.ID == "qwen3.5-27b" {
			rows = append(rows, model)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("AssembleWithOptions() returned %d rows for studio/qwen3.5-27b, want 2: %#v", len(rows), rows)
	}
	got := map[string]KnownModel{}
	for _, row := range rows {
		got[row.EndpointName+"|"+row.EndpointBaseURL+"|"+row.ServerInstance] = row
	}
	for _, want := range []struct {
		endpointName string
		endpointBase string
		server       string
	}{
		{endpointName: "vidar", endpointBase: "http://vidar:1234/v1", server: "vidar:1234"},
		{endpointName: "bragi", endpointBase: "http://bragi:1234/v1", server: "bragi:1234"},
	} {
		key := want.endpointName + "|" + want.endpointBase + "|" + want.server
		row, ok := got[key]
		if !ok {
			t.Fatalf("missing endpoint row %s; got %#v", key, rows)
		}
		if row.ProviderType != "lmstudio" {
			t.Fatalf("ProviderType = %q, want lmstudio: %#v", row.ProviderType, row)
		}
		if row.Harness != "" {
			t.Fatalf("Harness = %q, want empty for endpoint-backed provider: %#v", row.Harness, row)
		}
	}
}

func TestAssembleSubscriptionHarnessRetainsHarnessIdentity(t *testing.T) {
	t.Setenv("PATH", "")
	cache := &discoverycache.Cache{Root: t.TempDir()}
	capturedAt := time.Date(2026, 5, 12, 12, 0, 0, 0, time.UTC)
	writeDiscoveryFixture(t, cache, "claude-subscription", capturedAt, []string{"claude-sonnet-4-20250514"})

	cfg := &Config{Providers: map[string]providermodel.ProviderConfig{
		"claude-subscription": {Type: "claude", Billing: string(modelcatalog.BillingModelSubscription)},
	}}
	cat := loadTestCatalog(t)

	snapshot, err := AssembleWithOptions(context.Background(), cfg, cat, cache, AssembleOptions{Discovery: testDiscovery, Refresh: RefreshNone})
	if err != nil {
		t.Fatalf("AssembleWithOptions() error = %v", err)
	}
	if len(snapshot.Models) != 1 {
		t.Fatalf("AssembleWithOptions() returned %d models, want 1", len(snapshot.Models))
	}
	model := snapshot.Models[0]
	if model.Provider != "claude-subscription" {
		t.Fatalf("Provider = %q, want claude-subscription", model.Provider)
	}
	if model.ProviderType != "claude" {
		t.Fatalf("ProviderType = %q, want claude", model.ProviderType)
	}
	if model.Harness != "claude" {
		t.Fatalf("Harness = %q, want claude", model.Harness)
	}
	if model.EndpointName != "claude-subscription" {
		t.Fatalf("EndpointName = %q, want claude-subscription", model.EndpointName)
	}
	if model.ServerInstance != "claude-subscription" {
		t.Fatalf("ServerInstance = %q, want claude-subscription", model.ServerInstance)
	}
	if model.Billing != modelcatalog.BillingModelSubscription {
		t.Fatalf("Billing = %q, want subscription", model.Billing)
	}
}

func writeDiscoveryFixture(t *testing.T, cache *discoverycache.Cache, source string, capturedAt time.Time, models []string) {
	t.Helper()
	payload, err := json.Marshal(discoveryPayload{
		CapturedAt: capturedAt,
		Models:     models,
		Source:     "test-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	src := discoverycache.Source{
		Tier:            "discovery",
		Name:            source,
		TTL:             time.Hour,
		RefreshDeadline: time.Second,
	}
	if err := cache.Refresh(src, func(context.Context) ([]byte, error) { return payload, nil }); err != nil {
		t.Fatal(err)
	}
}

func loadTestCatalog(t *testing.T) *modelcatalog.Catalog {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "models.yaml")
	data := []byte(`
version: 5
catalog_version: test
policies:
  default:
    min_power: 1
    max_power: 10
providers:
  openrouter:
    type: openrouter
    include_by_default: true
  sindri-llamacpp:
    type: llama-server
    include_by_default: true
  vidar-ds4:
    type: ds4
    include_by_default: true
models:
  gpt-5.5:
    family: gpt
    status: active
    provider_system: openai
    quota_pool: openai-frontier
    power: 10
    cost_input_per_m: 1.25
    cost_output_per_m: 10.5
    context_window: 400000
    reasoning_levels: [low, medium, high]
  gpt-5.4-mini:
    family: gpt
    status: active
    provider_system: openai
    power: 6
    cost_input_per_m: 0.20
    cost_output_per_m: 0.80
    context_window: 200000
  claude-opus-4.5:
    family: claude
    status: active
    provider_system: anthropic
    power: 10
    cost_input_per_m: 3
    cost_output_per_m: 15
    context_window: 200000
  catalog-only-model:
    family: test
    status: active
    provider_system: openai
    power: 5
    exact_pin_only: true
`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := modelcatalog.Load(modelcatalog.LoadOptions{ManifestPath: path, RequireExternal: true})
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func requireRuntimeSignal(t *testing.T, cache *discoverycache.Cache, sig runtimesignals.Signal) {
	t.Helper()
	if err := runtimesignals.Write(cache, sig); err != nil {
		t.Fatal(err)
	}
}
