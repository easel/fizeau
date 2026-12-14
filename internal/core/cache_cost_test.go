package core

import (
	"context"
	"reflect"
	"testing"

	"github.com/easel/fizeau/telemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestModelPricingHasCacheFields checks the cache price dimensions
// available through the core alias of the shared pricing table.
func TestModelPricingHasCacheFields(t *testing.T) {
	pricing := reflect.TypeFor[ModelPricing]()
	for _, field := range []string{"CacheReadPerM", "CacheWritePerM"} {
		got, ok := pricing.FieldByName(field)
		if !ok || got.Type.Kind() != reflect.Float64 {
			t.Errorf("ModelPricing.%s must be a float64 field", field)
		}
	}
}

// TestNativeLoopPopulatesCacheCostAttribution verifies that when the
// native loop falls back to per-MTok configured pricing, cache-read and
// cache-write costs are computed from the manifest cache rates and surfaced
// on CostAttribution.CacheReadAmount / CacheWriteAmount as non-nil pointers.
// Bead D AC#3.
func TestNativeLoopPopulatesCacheCostAttribution(t *testing.T) {
	const inputPerM, outputPerM = 3.0, 15.0
	const cacheReadPerM, cacheWritePerM = 0.30, 3.75

	provider := &mockProvider{
		responses: []Response{
			{
				Content: "done",
				Usage: TokenUsage{
					Input:      10_000,
					Output:     2_000,
					CacheRead:  1_000,
					CacheWrite: 500,
					Total:      13_500,
				},
				Model: "claude-sonnet-4.6",
				Attempt: &AttemptMetadata{
					ProviderName:   "anthropic",
					ProviderSystem: "anthropic",
					RequestedModel: "claude-sonnet-4.6",
					ResponseModel:  "claude-sonnet-4.6",
					ResolvedModel:  "claude-sonnet-4.6",
					Cost:           &CostAttribution{Source: CostSourceUnknown},
				},
			},
		},
	}

	tel := telemetry.New(telemetry.Config{
		Pricing: telemetry.RuntimePricing{
			"anthropic": {
				"claude-sonnet-4.6": {
					InputPerMTok:   inputPerM,
					OutputPerMTok:  outputPerM,
					CacheReadPerM:  cacheReadPerM,
					CacheWritePerM: cacheWritePerM,
					Currency:       "USD",
					PricingRef:     "anthropic/claude-sonnet-4.6",
				},
			},
		},
	})

	result, err := Run(context.Background(), Request{
		Prompt:    "test",
		Provider:  provider,
		Telemetry: tel,
	})
	require.NoError(t, err)
	assert.Equal(t, StatusSuccess, result.Status)

	cost := provider.responses[0].Attempt.Cost
	require.NotNil(t, cost)
	assert.Equal(t, CostSourceConfigured, cost.Source)

	wantCacheRead := 1000.0 / 1_000_000 * cacheReadPerM
	wantCacheWrite := 500.0 / 1_000_000 * cacheWritePerM
	wantTotal := 10000.0/1_000_000*inputPerM +
		2000.0/1_000_000*outputPerM +
		wantCacheRead + wantCacheWrite

	require.NotNil(t, cost.CacheReadAmount, "CacheReadAmount must be non-nil when cache rates configured")
	require.NotNil(t, cost.CacheWriteAmount, "CacheWriteAmount must be non-nil when cache rates configured")
	assert.InDelta(t, wantCacheRead, *cost.CacheReadAmount, 1e-12)
	assert.InDelta(t, wantCacheWrite, *cost.CacheWriteAmount, 1e-12)

	require.NotNil(t, cost.Amount)
	assert.InDelta(t, wantTotal, *cost.Amount, 1e-12)
	assert.InDelta(t, wantTotal, result.CostUSD, 1e-12)
}

// TestCachePolicyOffZerosCacheAttribution verifies that when CachePolicy is
// "off", CacheReadAmount and CacheWriteAmount are emitted as explicit
// *float64(0.0) — distinguishing "caller opted out" from "harness/provider
// did not report" (nil). Bead D AC#4.
func TestCachePolicyOffZerosCacheAttribution(t *testing.T) {
	provider := &mockProvider{
		responses: []Response{
			{
				Content: "done",
				Usage:   TokenUsage{Input: 10_000, Output: 2_000, Total: 12_000},
				Model:   "claude-sonnet-4.6",
				Attempt: &AttemptMetadata{
					ProviderName:   "anthropic",
					ProviderSystem: "anthropic",
					RequestedModel: "claude-sonnet-4.6",
					ResponseModel:  "claude-sonnet-4.6",
					ResolvedModel:  "claude-sonnet-4.6",
					Cost:           &CostAttribution{Source: CostSourceUnknown},
				},
			},
		},
	}

	tel := telemetry.New(telemetry.Config{
		Pricing: telemetry.RuntimePricing{
			"anthropic": {
				"claude-sonnet-4.6": {
					InputPerMTok:   3.0,
					OutputPerMTok:  15.0,
					CacheReadPerM:  0.30,
					CacheWritePerM: 3.75,
					Currency:       "USD",
					PricingRef:     "anthropic/claude-sonnet-4.6",
				},
			},
		},
	})

	_, err := Run(context.Background(), Request{
		Prompt:      "test",
		Provider:    provider,
		Telemetry:   tel,
		CachePolicy: "off",
	})
	require.NoError(t, err)

	cost := provider.responses[0].Attempt.Cost
	require.NotNil(t, cost)
	require.NotNil(t, cost.CacheReadAmount, "CachePolicy=off must emit explicit *float64(0.0), not nil")
	require.NotNil(t, cost.CacheWriteAmount, "CachePolicy=off must emit explicit *float64(0.0), not nil")
	assert.Equal(t, 0.0, *cost.CacheReadAmount)
	assert.Equal(t, 0.0, *cost.CacheWriteAmount)
}

// TestCacheAttributionNilWhenHarnessReportsZeroAndPolicyDefault verifies the
// nil leg of the cache-amount convention: when CachePolicy is unset/default
// AND the harness reports zero cache-read/write tokens, the CacheReadAmount
// and CacheWriteAmount pointers must be nil (not explicit zero). This
// preserves the distinction reviewer flagged in agent-6e2ebcdb: nil = "not
// reported by this harness/provider"; explicit zero = CachePolicy=off.
func TestCacheAttributionNilWhenHarnessReportsZeroAndPolicyDefault(t *testing.T) {
	provider := &mockProvider{
		responses: []Response{
			{
				Content: "done",
				Usage:   TokenUsage{Input: 10_000, Output: 2_000, Total: 12_000},
				Model:   "claude-sonnet-4.6",
				Attempt: &AttemptMetadata{
					ProviderName:   "anthropic",
					ProviderSystem: "anthropic",
					RequestedModel: "claude-sonnet-4.6",
					ResponseModel:  "claude-sonnet-4.6",
					ResolvedModel:  "claude-sonnet-4.6",
					Cost:           &CostAttribution{Source: CostSourceUnknown},
				},
			},
		},
	}

	tel := telemetry.New(telemetry.Config{
		Pricing: telemetry.RuntimePricing{
			"anthropic": {
				"claude-sonnet-4.6": {
					InputPerMTok:   3.0,
					OutputPerMTok:  15.0,
					CacheReadPerM:  0.30,
					CacheWritePerM: 3.75,
					Currency:       "USD",
					PricingRef:     "anthropic/claude-sonnet-4.6",
				},
			},
		},
	})

	_, err := Run(context.Background(), Request{
		Prompt:    "test",
		Provider:  provider,
		Telemetry: tel,
		// CachePolicy unset == default
	})
	require.NoError(t, err)

	cost := provider.responses[0].Attempt.Cost
	require.NotNil(t, cost)
	assert.Nil(t, cost.CacheReadAmount, "CacheReadAmount must be nil when harness reports zero cache-read tokens and CachePolicy is default")
	assert.Nil(t, cost.CacheWriteAmount, "CacheWriteAmount must be nil when harness reports zero cache-write tokens and CachePolicy is default")
}
