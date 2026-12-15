package serviceimpl

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/easel/fizeau/internal/modelcatalog"
	"github.com/easel/fizeau/internal/modelsnapshot"
	"github.com/easel/fizeau/internal/routing"
)

func TestBuildRoutingInputsPreservesSnapshotEvidence(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)
	baseSuccess := map[string]float64{"local/model": 0.75}
	base := routing.Inputs{
		ProviderSuccessRate: baseSuccess,
		Now:                 time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC),
	}

	input := RoutingInputsInput{
		Base: base,
		Harnesses: []routing.HarnessEntry{
			{
				Name:                "fiz",
				Available:           true,
				AutoRoutingEligible: true,
				SupportsTools:       true,
			},
			{
				Name:                "claude",
				Surface:             "claude",
				Available:           true,
				AutoRoutingEligible: true,
				IsSubscription:      true,
				DefaultModel:        "sonnet-4.6",
				SupportedModels:     []string{"sonnet"},
			},
		},
		Providers: map[string]ProviderEntry{
			"local": {
				Type:                "lmstudio",
				BaseURL:             "http://local.invalid/v1",
				ServerInstance:      "local-default",
				Model:               "plain-model",
				Billing:             modelcatalog.BillingModelFixed,
				IncludeByDefault:    false,
				IncludeByDefaultSet: true,
				ContextWindow:       131072,
				Endpoints: []ProviderEndpoint{
					{Name: "alpha", BaseURL: "http://alpha.invalid/v1", ServerInstance: "alpha-instance"},
					{Name: "beta", BaseURL: "http://beta.invalid/v1", ServerInstance: "beta-instance"},
				},
			},
			"remote": {
				Type:                "openrouter",
				BaseURL:             "https://remote.invalid/v1",
				Model:               "priced-model",
				Billing:             modelcatalog.BillingModelPerToken,
				IncludeByDefault:    true,
				IncludeByDefaultSet: true,
			},
			"broken": {
				Type:        "openai",
				Model:       "priced-model",
				ConfigError: "bad config",
			},
		},
		ProviderNames:    []string{"local", "remote", "broken"},
		HasServiceConfig: true,
		Snapshot: modelsnapshot.ModelSnapshot{Models: []modelsnapshot.KnownModel{
			{
				Provider:        "local",
				ProviderType:    "lmstudio",
				ID:              "dflash",
				CatalogID:       "priced-model",
				EndpointName:    "alpha",
				EndpointBaseURL: "http://alpha.invalid/v1",
				ServerInstance:  "alpha-instance",
				ContextWindow:   65536,
			},
			{
				Provider:        "local",
				ProviderType:    "lmstudio",
				ID:              "plain-model",
				EndpointName:    "beta",
				EndpointBaseURL: "http://beta.invalid/v1",
				ServerInstance:  "beta-instance",
				ContextWindow:   32768,
			},
			{
				Provider:            "remote",
				ProviderType:        "openrouter",
				ID:                  "priced-model",
				EndpointName:        "remote",
				EndpointBaseURL:     "https://remote.invalid/v1",
				ContextWindow:       65536,
				ContextWindowSource: routing.ContextSourceProviderAPI,
			},
			{Provider: "broken", ID: "priced-model"},
			{Provider: "not-configured", ID: "priced-model"},
			{Provider: "local", Harness: "codex", ID: "priced-model"},
		}},
		Catalog:                 cat,
		LocalCostUSDPer1kTokens: 0.0042,
	}

	got := BuildRoutingInputs(input)
	if got.ProviderSuccessRate["local/model"] != baseSuccess["local/model"] || !got.Now.Equal(base.Now) {
		t.Fatalf("base routing evidence was not preserved: %#v", got)
	}
	if len(got.Harnesses) != 2 {
		t.Fatalf("harness count = %d, want 2", len(got.Harnesses))
	}

	fiz := got.Harnesses[0]
	if fiz.Name != "fiz" || !fiz.Available || !fiz.AutoRoutingEligible {
		t.Fatalf("fiz harness state = %#v, want available/auto-routable", fiz)
	}
	if len(fiz.Providers) != 3 {
		t.Fatalf("fiz providers = %d, want 3: %#v", len(fiz.Providers), fiz.Providers)
	}
	if fiz.Providers[0].Name != "local@alpha" || fiz.Providers[1].Name != "local@beta" || fiz.Providers[2].Name != "remote" {
		t.Fatalf("provider ordering/names = %q/%q/%q, want local@alpha/local@beta/remote", fiz.Providers[0].Name, fiz.Providers[1].Name, fiz.Providers[2].Name)
	}

	alpha := fiz.Providers[0]
	if alpha.EndpointName != "alpha" || alpha.ServerInstance != "alpha-instance" || !alpha.DiscoveryAttempted {
		t.Fatalf("alpha endpoint evidence = %#v", alpha)
	}
	if alpha.CatalogIDByModel["dflash"] != "priced-model" {
		t.Fatalf("alpha catalog alias map = %#v, want dflash -> priced-model", alpha.CatalogIDByModel)
	}
	if !containsString(alpha.DiscoveredIDs, "dflash") || !containsString(alpha.DiscoveredIDs, "plain-model") {
		t.Fatalf("alpha discovered/default IDs = %#v, want dflash and configured plain-model", alpha.DiscoveredIDs)
	}
	if alpha.ContextWindows["dflash"] != 131072 || alpha.ContextWindowSources["dflash"] != routing.ContextSourceProviderConfig {
		t.Fatalf("alpha context evidence = %d/%q, want 131072/%q", alpha.ContextWindows["dflash"], alpha.ContextWindowSources["dflash"], routing.ContextSourceProviderConfig)
	}
	if !alpha.ExcludeFromDefaultRouting {
		t.Fatal("alpha provider lost include_by_default=false evidence")
	}
	if alpha.ActualCashSpend || alpha.CostSource != routing.CostSourceUserConfig || !floatNearRoutingInput(alpha.CostUSDPer1kTokens, 0.0042) {
		t.Fatalf("alpha local cost evidence = %#v", alpha)
	}

	remote := fiz.Providers[2]
	if !remote.ActualCashSpend || remote.CostSource != routing.CostSourceCatalog || !floatNearRoutingInput(remote.CostUSDPer1kTokens, 0.003) {
		t.Fatalf("remote catalog cost evidence = %#v, want metered 0.003", remote)
	}
	if remote.ContextWindows["priced-model"] != 65536 || remote.ContextWindowSources["priced-model"] != routing.ContextSourceProviderAPI {
		t.Fatalf("remote context evidence = %d/%q, want 65536/provider_api", remote.ContextWindows["priced-model"], remote.ContextWindowSources["priced-model"])
	}

	claude := got.Harnesses[1]
	if len(claude.AutoRoutingModels) != 2 || claude.AutoRoutingModels[0] != "sonnet-4.6" || claude.AutoRoutingModels[1] != "haiku-5.5" {
		t.Fatalf("claude tier models = %#v, want power-sorted sonnet then haiku", claude.AutoRoutingModels)
	}
	if len(claude.Providers) != 1 || claude.Providers[0].Billing != modelcatalog.BillingModelSubscription || claude.Providers[0].ActualCashSpend {
		t.Fatalf("claude subscription projection = %#v", claude.Providers)
	}
	if got.ModelEligibility == nil {
		t.Fatal("ModelEligibility is nil")
	}
	haiku, ok := got.ModelEligibility("haiku")
	if !ok || !haiku.ExactPinOnly || haiku.AutoRoutable {
		t.Fatalf("haiku eligibility = %#v/%t, want exact-pin-only", haiku, ok)
	}
	priced, ok := got.ModelEligibility("priced-model")
	if !ok || priced.Power != 8 {
		t.Fatalf("priced-model eligibility = %#v/%t, want power 8", priced, ok)
	}
	if got.ReasoningResolver == nil {
		t.Fatal("ReasoningResolver is nil")
	}
	if reasoning, ok := got.ReasoningResolver("default", "claude"); !ok || reasoning != "high" {
		t.Fatalf("default claude reasoning = %q/%t, want high/true", reasoning, ok)
	}
}

func TestRoutingCostProjectionPreservesPolicyAndSubscriptionCurve(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)

	if !ProviderTypeUsesFixedBilling("llama-server") {
		t.Fatal("llama-server must remain a fixed-billing provider type")
	}
	fixedUnknown := routing.ProviderEntry{DefaultModel: "plain-model"}
	ApplyEndpointRoutingCost(&fixedUnknown, ProviderEntry{Type: "lmstudio"}, cat, 0)
	if fixedUnknown.ActualCashSpend || fixedUnknown.CostSource != routing.CostSourceUnknown || fixedUnknown.CostUSDPer1kTokens != 0 {
		t.Fatalf("fixed unknown cost = %#v", fixedUnknown)
	}

	fixedConfigured := routing.ProviderEntry{DefaultModel: "plain-model"}
	ApplyEndpointRoutingCost(&fixedConfigured, ProviderEntry{Type: "lmstudio"}, cat, 0.0042)
	if fixedConfigured.ActualCashSpend || fixedConfigured.CostSource != routing.CostSourceUserConfig || !floatNearRoutingInput(fixedConfigured.CostUSDPer1kTokens, 0.0042) {
		t.Fatalf("fixed configured cost = %#v", fixedConfigured)
	}

	metered := routing.ProviderEntry{DefaultModel: "priced-model"}
	ApplyEndpointRoutingCost(&metered, ProviderEntry{Type: "openrouter"}, cat, 0)
	if !metered.ActualCashSpend || metered.CostSource != routing.CostSourceCatalog || !floatNearRoutingInput(metered.CostUSDPer1kTokens, 0.003) {
		t.Fatalf("metered catalog cost = %#v", metered)
	}

	lowQuotaUse := routing.HarnessEntry{
		Name:              "claude",
		IsSubscription:    true,
		DefaultModel:      "sonnet-4.6",
		QuotaPercentUsed:  10,
		AutoRoutingModels: []string{"sonnet-4.6", "haiku-5.5"},
	}
	highQuotaUse := lowQuotaUse
	highQuotaUse.QuotaPercentUsed = 95
	ApplySubscriptionRoutingCost(&lowQuotaUse, cat)
	ApplySubscriptionRoutingCost(&highQuotaUse, cat)
	if len(lowQuotaUse.Providers) != 1 || len(highQuotaUse.Providers) != 1 {
		t.Fatalf("subscription provider counts = %d/%d, want 1/1", len(lowQuotaUse.Providers), len(highQuotaUse.Providers))
	}
	lowCost := lowQuotaUse.Providers[0]
	highCost := highQuotaUse.Providers[0]
	if !floatNearRoutingInput(lowCost.CostUSDPer1kTokens, 0.009) || !floatNearRoutingInput(highCost.CostUSDPer1kTokens, 0.009) {
		t.Fatalf("subscription shadow costs = %v/%v, want flat 0.009", lowCost.CostUSDPer1kTokens, highCost.CostUSDPer1kTokens)
	}
	if lowCost.CostSource != routing.CostSourceSubscription || lowCost.ActualCashSpend {
		t.Fatalf("subscription billing evidence = %#v", lowCost)
	}
	if !floatNearRoutingInput(lowCost.CostUSDPer1kTokensByModel["sonnet-4.6"], 0.009) || !floatNearRoutingInput(lowCost.CostUSDPer1kTokensByModel["haiku-5.5"], 0.0015) {
		t.Fatalf("subscription per-tier costs = %#v", lowCost.CostUSDPer1kTokensByModel)
	}

	// Unknown subscription defaults retain the legacy policy fallback. The
	// default policy resolves to the highest-powered agent.openai model.
	fallback := routing.HarnessEntry{Name: "codex", IsSubscription: true, DefaultModel: "missing-model"}
	ApplySubscriptionRoutingCost(&fallback, cat)
	if len(fallback.Providers) != 1 || !floatNearRoutingInput(fallback.Providers[0].CostUSDPer1kTokens, 0.003) {
		t.Fatalf("subscription fallback policy cost = %#v, want 0.003", fallback.Providers)
	}

	curve := NormalizeSubscriptionCostCurve(nil)
	wantCurve := SubscriptionCostCurve{
		FreeUntilPercent:   70,
		LowUntilPercent:    80,
		MediumUntilPercent: 90,
		LowMultiplier:      0.1,
		MediumMultiplier:   0.3,
		HighMultiplier:     1.2,
	}
	if curve != wantCurve {
		t.Fatalf("default subscription curve = %#v, want %#v", curve, wantCurve)
	}
	baseCost := 0.01
	for _, tc := range []struct {
		used int
		want float64
	}{
		{used: 70, want: 0},
		{used: 75, want: 0.001},
		{used: 85, want: 0.003},
		{used: 92, want: 0.012},
	} {
		if got := SubscriptionEffectiveCostUSDPer1kTokens(baseCost, tc.used, curve); !floatNearRoutingInput(got, tc.want) {
			t.Fatalf("legacy curve at %d%% = %v, want %v", tc.used, got, tc.want)
		}
	}
}

func TestBuildRoutingInputsProjectsPerProviderCatalogCosts(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)
	providers := map[string]ProviderEntry{
		"alpha": {Type: "openai", Model: "alpha-provider-model"},
		"beta":  {Type: "openai", Model: "beta-provider-model"},
		"gamma": {Type: "openai", Model: "gamma-provider-model"},
	}
	rows := make([]modelsnapshot.KnownModel, 0, len(providers))
	for name, provider := range providers {
		rows = append(rows, modelsnapshot.KnownModel{Provider: name, ID: provider.Model})
	}
	got := BuildRoutingInputs(RoutingInputsInput{
		Harnesses:        []routing.HarnessEntry{{Name: "fiz", Available: true, AutoRoutingEligible: true}},
		Providers:        providers,
		ProviderNames:    []string{"alpha", "beta", "gamma"},
		HasServiceConfig: true,
		Snapshot:         modelsnapshot.ModelSnapshot{Models: rows},
		Catalog:          cat,
	})
	if len(got.Harnesses) != 1 || len(got.Harnesses[0].Providers) != 3 {
		t.Fatalf("provider projection = %#v, want three fiz providers", got.Harnesses)
	}
	want := map[string]float64{"alpha": 0.002, "beta": 0.003, "gamma": 0.006}
	for _, provider := range got.Harnesses[0].Providers {
		if provider.CostSource != routing.CostSourceCatalog || !provider.ActualCashSpend ||
			!floatNearRoutingInput(provider.CostUSDPer1kTokens, want[provider.Name]) {
			t.Fatalf("provider %q cost evidence = %#v, want catalog cost %v", provider.Name, provider, want[provider.Name])
		}
	}
}

func TestSnapshotContextWindowPrecedenceAndCatalogFallback(t *testing.T) {
	cat := loadRoutingInputsTestCatalog(t)
	tests := []struct {
		name           string
		provider       ProviderEntry
		model          string
		snapshotWindow int
		snapshotSource string
		wantWindow     int
		wantSource     string
	}{
		{
			name:     "provider config wins over provider API",
			provider: ProviderEntry{ContextWindow: 4096}, model: "priced-model",
			snapshotWindow: 65536, snapshotSource: routing.ContextSourceProviderAPI,
			wantWindow: 4096, wantSource: routing.ContextSourceProviderConfig,
		},
		{
			name:  "provider API wins over catalog",
			model: "priced-model", snapshotWindow: 65536, snapshotSource: routing.ContextSourceProviderAPI,
			wantWindow: 65536, wantSource: routing.ContextSourceProviderAPI,
		},
		{
			name:  "legacy snapshot is catalog evidence",
			model: "priced-model", snapshotWindow: 131072,
			wantWindow: 131072, wantSource: routing.ContextSourceCatalog,
		},
		{
			name:       "catalog fallback",
			model:      "priced-model",
			wantWindow: 262144, wantSource: routing.ContextSourceCatalog,
		},
		{
			name:       "unknown stays raw",
			model:      "unknown-model",
			wantWindow: 0, wantSource: routing.ContextSourceUnknown,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			window, source := SnapshotContextWindow(tc.provider, cat, tc.model, tc.snapshotWindow, tc.snapshotSource)
			if window != tc.wantWindow || source != tc.wantSource {
				t.Fatalf("SnapshotContextWindow() = %d/%q, want %d/%q", window, source, tc.wantWindow, tc.wantSource)
			}
		})
	}
}

func TestBuildProviderContextWindowsPreservesUnknown(t *testing.T) {
	windows, sources := BuildProviderContextWindows(
		context.Background(),
		ProviderEntry{Model: "unknown-model"},
		nil,
		[]string{"unknown-model"},
	)
	if windows != nil || sources != nil {
		t.Fatalf("routing context evidence=%v/%v, want nil for unknown named model", windows, sources)
	}
}

func TestRoutingModelEligibilityHonoursCatalogFastFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yaml")
	manifest := `
version: 5
generated_at: 2026-12-14T00:00:00Z
catalog_version: fast-flag-test
policies:
  default:
    min_power: 5
    max_power: 9
models:
  flagged-variant:
    family: alpha
    status: active
    power: 8
    fast: true
    surfaces:
      agent.openai: flagged-variant
  plain-model:
    family: alpha
    status: active
    power: 8
    surfaces:
      agent.openai: plain-model
  pin-only-model:
    family: alpha
    status: active
    power: 5
    exact_pin_only: true
    surfaces:
      agent.openai: pin-only-model
`
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := modelcatalog.Load(modelcatalog.LoadOptions{ManifestPath: path, RequireExternal: true})
	if err != nil {
		t.Fatal(err)
	}
	if modelcatalog.IsFastModel("flagged-variant") {
		t.Fatal("flagged-variant must be fast by catalog flag only")
	}
	catalogElig, ok := cat.ModelEligibility("flagged-variant")
	if !ok || !catalogElig.Fast {
		t.Fatalf("catalog eligibility = %+v ok=%v, want Fast", catalogElig, ok)
	}

	lookupEntries := []routing.HarnessEntry{{
		Name:      "fiz",
		Available: true,
		Providers: []routing.ProviderEntry{{
			Name:          "xai",
			DefaultModel:  "flagged-variant",
			DiscoveredIDs: []string{"flagged-variant", "plain-model", "pin-only-model"},
		}},
	}}
	lookup := RoutingModelEligibility(lookupEntries, cat)
	if lookup == nil {
		t.Fatal("RoutingModelEligibility returned nil")
	}
	flagged, ok := lookup("flagged-variant")
	if !ok || !flagged.Fast {
		t.Fatalf("lookup(flagged-variant) = %+v ok=%v, want Fast", flagged, ok)
	}
	plain, ok := lookup("plain-model")
	if !ok || plain.Fast {
		t.Fatalf("lookup(plain-model) = %+v ok=%v, want not Fast", plain, ok)
	}
	if reason, fr := routing.CheckPowerEligibility(lookup, "flagged-variant", routing.Request{Provider: "xai"}); reason == "" || fr != routing.FilterReasonExactPinOnly {
		t.Fatalf("provider pin of catalog-fast model = (%q, %q)", reason, fr)
	}
	if reason, fr := routing.CheckPowerEligibility(lookup, "flagged-variant", routing.Request{Model: "flagged-variant"}); reason != "" || fr != routing.FilterReasonEligible {
		t.Fatalf("exact pin of catalog-fast model = (%q, %q)", reason, fr)
	}
	if reason, fr := routing.CheckPowerEligibility(lookup, "pin-only-model", routing.Request{Provider: "xai"}); reason != "" || fr != routing.FilterReasonEligible {
		t.Fatalf("provider pin of non-fast exact-pin-only model = (%q, %q)", reason, fr)
	}

	resolveEntries := []routing.HarnessEntry{{
		Name:                "fiz",
		Surface:             "embedded-openai",
		CostClass:           "expensive",
		AutoRoutingEligible: true,
		Available:           true,
		ExactPinSupport:     true,
		SupportsTools:       true,
		Providers: []routing.ProviderEntry{{
			Name:          "xai",
			Billing:       modelcatalog.BillingModelPerToken,
			DefaultModel:  "flagged-variant",
			SupportsTools: true,
		}},
	}}
	dec, err := routing.Resolve(routing.Request{Provider: "xai"}, routing.Inputs{
		Harnesses:        resolveEntries,
		ModelEligibility: lookup,
	})
	if err == nil {
		t.Fatalf("provider-only pin selected %#v", dec)
	}
	if len(dec.Candidates) == 0 || dec.Candidates[0].FilterReason != routing.FilterReasonExactPinOnly {
		t.Fatalf("candidates = %#v", dec.Candidates)
	}
}

func loadRoutingInputsTestCatalog(t *testing.T) *modelcatalog.Catalog {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.yaml")
	manifest := `
version: 5
generated_at: 2026-07-14T00:00:00Z
catalog_version: routing-inputs-test
policies:
  default:
    min_power: 5
    max_power: 8
    allow_local: true
models:
  priced-model:
    family: priced
    status: active
    power: 8
    cost_input_per_m: 2
    cost_output_per_m: 4
    context_window: 262144
    reasoning_default: medium
    surfaces:
      agent.openai: priced-model
  plain-model:
    family: plain
    status: active
    power: 5
    context_window: 32768
    no_tools: true
    surfaces:
      agent.openai: plain-model
  alpha-provider-model:
    family: same
    status: active
    cost_input_per_m: 1
    cost_output_per_m: 3
    surfaces: {agent.openai: alpha-provider-model}
  beta-provider-model:
    family: same
    status: active
    cost_input_per_m: 2
    cost_output_per_m: 4
    surfaces: {agent.openai: beta-provider-model}
  gamma-provider-model:
    family: same
    status: active
    cost_input_per_m: 4
    cost_output_per_m: 8
    surfaces: {agent.openai: gamma-provider-model}
  claude-sonnet-4.6:
    family: claude
    status: active
    power: 8
    cost_input_per_m: 3
    cost_output_per_m: 15
    context_window: 200000
    reasoning_default: high
    surfaces:
      claude-code: sonnet-4.6
  claude-haiku-5.5:
    family: claude
    status: active
    power: 3
    exact_pin_only: true
    cost_input_per_m: 1
    cost_output_per_m: 2
    context_window: 200000
    reasoning_default: low
    surfaces:
      claude-code: haiku-5.5
`
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write catalog fixture: %v", err)
	}
	cat, err := modelcatalog.Load(modelcatalog.LoadOptions{ManifestPath: path, RequireExternal: true})
	if err != nil {
		t.Fatalf("load catalog fixture: %v", err)
	}
	return cat
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func floatNearRoutingInput(got, want float64) bool {
	return math.Abs(got-want) < 1e-12
}
