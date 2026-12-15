package modelcatalog

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedManifest_GrokAndComposerPricingAndFastExclusions(t *testing.T) {
	cat, err := Default()
	require.NoError(t, err)

	pricing := cat.PricingFor()

	cases := []struct {
		id            string
		input         float64
		cacheRead     float64
		output        float64
		contextWindow int
		fast          bool
	}{
		{id: "composer-2.5", input: 0.5, cacheRead: 0.2, output: 2.5},
		{id: "composer-2.5-fast", input: 3.0, cacheRead: 0.5, output: 15.0, fast: true},
		{id: "grok-4.5", input: 2.0, cacheRead: 0.5, output: 6.0, contextWindow: 500000},
		{id: "grok-4.5-fast", input: 4.0, cacheRead: 1.0, output: 18.0, fast: true},
		{id: "grok-4.6", input: 2.0, cacheRead: 0.5, output: 6.0},
		{id: "grok-4.6-fast", input: 4.0, cacheRead: 1.0, output: 12.0, fast: true},
		{id: "grok-4.7", input: 2.0, cacheRead: 0.5, output: 6.0},
		{id: "grok-4.7-fast", input: 4.0, cacheRead: 1.0, output: 12.0, fast: true},
		{id: "grok-4.7-500k", input: 4.0, cacheRead: 1.0, output: 12.0, contextWindow: 500000},
		{id: "grok-4.7-500k-fast", input: 6.0, cacheRead: 1.5, output: 18.0, contextWindow: 500000, fast: true},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			entry, ok := cat.LookupModel(tc.id)
			require.True(t, ok, "catalog must contain %s", tc.id)
			assert.InDelta(t, tc.input, entry.CostInputPerM, 1e-9)
			assert.InDelta(t, tc.cacheRead, entry.CostCacheReadPerM, 1e-9)
			assert.InDelta(t, tc.output, entry.CostOutputPerM, 1e-9)
			if tc.contextWindow > 0 {
				assert.Equal(t, tc.contextWindow, entry.ContextWindow)
			}

			p, ok := pricing[tc.id]
			require.True(t, ok, "PricingFor must include %s", tc.id)
			assert.InDelta(t, tc.input, p.InputPerMTok, 1e-9)
			assert.InDelta(t, tc.cacheRead, p.CacheReadPerM, 1e-9)
			assert.InDelta(t, tc.output, p.OutputPerMTok, 1e-9)

			if tc.fast {
				assert.Equal(t, statusDeprecated, entry.Status, "Fast variant %s must be marked not to be used", tc.id)
				assert.Equal(t, 0, entry.Power, "Fast variant %s must have power 0", tc.id)
				assert.True(t, entry.ExactPinOnly, "Fast variant %s must set exact_pin_only", tc.id)
				assert.False(t, entry.AutoRoutable(), "Fast variant %s must not be auto-routable", tc.id)
			}
		})
	}
}

func TestEmbeddedManifest_QwenLocalCalibratedEntries(t *testing.T) {
	cat, err := Default()
	require.NoError(t, err)

	cases := []struct {
		id     string
		power  int
		suites map[string]float64 // suite key suffix -> expected quality
	}{
		{
			id:    "qwen4-35b-a3b",
			power: 6,
			suites: map[string]float64{
				"fizbench/coding:think-off":       0.4,
				"fizbench/composite:think-off":    0.695,
				"fizbench/long_context:think-off": 1.0,
				"fizbench/reasoning:think-off":    0.8,
				"fizbench/tool_use:think-off":     0.75,
				"fizbench/coding:think-on":        0.6,
				"fizbench/composite:think-on":     0.855,
				"fizbench/long_context:think-on":  1.0,
				"fizbench/reasoning:think-on":     0.9,
				"fizbench/tool_use:think-on":      1.0,
			},
		},
		{
			id:    "qwen3.5-9b",
			power: 6,
			suites: map[string]float64{
				"fizbench/coding:think-off":       0.9,
				"fizbench/composite:think-off":    0.97,
				"fizbench/long_context:think-off": 1.0,
				"fizbench/reasoning:think-off":    1.0,
				"fizbench/tool_use:think-off":     1.0,
				"fizbench/coding:think-on":        0.333333,
				"fizbench/composite:think-on":     0.65,
				"fizbench/long_context:think-on":  0.0,
				"fizbench/reasoning:think-on":     1.0,
				"fizbench/tool_use:think-on":      1.0,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			entry, ok := cat.LookupModel(tc.id)
			require.True(t, ok, "catalog must contain %s", tc.id)
			assert.Equal(t, deploymentClassLocalFree, entry.DeploymentClass)
			assert.Equal(t, tc.power, entry.Power)
			assert.InDelta(t, 0.0, entry.CostInputPerM, 1e-9)
			assert.InDelta(t, 0.0, entry.CostOutputPerM, 1e-9)
			assert.Equal(t, "fizbench-calibrate/v1", entry.PowerProvenance.Method)
			assert.Equal(t, "2026-12-15", entry.PowerProvenance.Recency)
			assert.NotEmpty(t, entry.PowerProvenance.OverrideReason)
			assert.Len(t, entry.Calibration, len(tc.suites))
			bySuite := make(map[string]CalibrationRecord, len(entry.Calibration))
			for _, rec := range entry.Calibration {
				bySuite[rec.Suite] = rec
			}
			for suite, wantQuality := range tc.suites {
				rec, ok := bySuite[suite]
				require.True(t, ok, "%s must carry calibration for %s", tc.id, suite)
				assert.InDelta(t, wantQuality, rec.Quality, 1e-6)
				assert.Greater(t, rec.NGraded, 0)
				assert.Equal(t, "empirical_calibration", rec.Method)
			}
		})
	}
}

func TestEmbeddedManifest_GeminiNeonAndHydrogenUnknownPrices(t *testing.T) {
	cat, err := Default()
	require.NoError(t, err)

	pricing := cat.PricingFor()

	neon, ok := cat.LookupModel("gemini-4-neon")
	require.True(t, ok, "catalog must contain gemini-4-neon")
	hydrogen, ok := cat.LookupModel("gemini-4-hydrogen")
	require.True(t, ok, "catalog must contain gemini-4-hydrogen")

	assert.Greater(t, neon.Power, hydrogen.Power, "Gemini 4 Neon is the premium tier above Gemini 4 Hydrogen")
	for id, entry := range map[string]ModelEntry{
		"gemini-4-neon":     neon,
		"gemini-4-hydrogen": hydrogen,
	} {
		assert.Equal(t, 0.0, entry.CostInputPerM, "%s price should be unknown (0)", id)
		assert.Equal(t, 0.0, entry.CostCacheReadPerM, "%s cache read price should be unknown (0)", id)
		assert.Equal(t, 0.0, entry.CostOutputPerM, "%s output price should be unknown (0)", id)
		assert.True(t, entry.ExactPinOnly, "%s must remain exact_pin_only", id)
		assert.False(t, entry.AutoRoutable(), "%s must not be auto-routable", id)
		_, inPricing := pricing[id]
		assert.False(t, inPricing, "%s with unknown price must not appear in PricingFor()", id)
	}
}
