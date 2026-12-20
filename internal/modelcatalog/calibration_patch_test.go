package modelcatalog

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const measuredPatchFixture = `manifest_version: 5
catalog_version: "2026-01-02"
patches:
  - model: "test-model"
    power: 7
    power_provenance:
      method: "fizbench-calibrate/v1"
      benchmarks: {coding: 75.0}
      recency: "2026-01-02"
      cost_input_per_m: 12
      cost_output_per_m: null
      deployment_class: "hosted"
      override_reason: null
    benchmark_as_of: "2026-01-03"
    swe_bench_verified: 63.5
    live_code_bench: true
`

const patchManifestFixture = `version: 5
catalog_version: test
policies:
  default: {min_power: 1, max_power: 10}
models:
  test-model:
    power: 5
    power_provenance: {method: cost_recency}
    deployment_class: local_free
    cost_input_per_m: 0
    cost_output_per_m: 3
    fast: true
    exact_pin_only: true
  second-model: {power: 4}
`

func TestApplyCalibrationPatch(t *testing.T) {
	updated, err := ApplyCalibrationPatch([]byte(patchManifestFixture), []byte(measuredPatchFixture))
	require.NoError(t, err)
	require.Contains(t, string(updated), "cost_input_per_m: 0")
	cat, err := loadManifest(updated, "test")
	require.NoError(t, err)
	require.Equal(t, "test", cat.Metadata().CatalogVersion)
	require.Len(t, cat.AllModels(), 2)
	row, ok := cat.LookupModel("test-model")
	require.True(t, ok)
	require.Equal(t, 7, row.Power)
	require.Equal(t, PowerProvenance{
		Method: measuredPowerMethod, Benchmarks: map[string]float64{"coding": 75},
		Recency: "2026-01-02", CostInputPerM: 12, DeploymentClass: "hosted",
	}, row.PowerProvenance)
	require.Equal(t, "2026-01-03", row.BenchmarkAsOf)
	require.Equal(t, 63.5, row.SWEBenchVerified)
	require.Equal(t, 1.0, row.LiveCodeBench)
	require.Equal(t, "local_free", row.DeploymentClass)
	require.Zero(t, row.CostInputPerM)
	require.Equal(t, 3.0, row.CostOutputPerM)
	require.True(t, row.Fast)
	require.True(t, row.ExactPinOnly)
	require.Empty(t, row.Calibration)
	second, ok := cat.LookupModel("second-model")
	require.True(t, ok)
	require.Equal(t, ModelEntry{Power: 4}, second)
}

func TestApplyCalibrationPatchRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct{ name, old, new, want string }{
		{"screening only", measuredPowerMethod, "screening_only", "requires measured provenance"},
		{"fractional power", "power: 7", "power: 7.5", "invalid power"},
		{"out-of-range power", "power: 7", "power: 11", "invalid power"},
		{"unknown model", "test-model", "other-model", "unknown model"},
		{"pricing field", "    power: 7", "    power: 7\n    cost_input_per_m: 99", "field cost_input_per_m not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch := strings.Replace(measuredPatchFixture, tc.old, tc.new, 1)
			updated, err := ApplyCalibrationPatch([]byte(patchManifestFixture), []byte(patch))
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, updated)
		})
	}
}
