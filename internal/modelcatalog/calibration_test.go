package modelcatalog

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCalibrationPreservesFastEligibility(t *testing.T) {
	const id = "test-fast"
	data := []byte(`version: 5
catalog_version: test
policies:
  default:
    min_power: 1
    max_power: 10
models:
  test-fast:
    power: 5
    exact_pin_only: true
    fast: true
`)
	record := CalibrationRecord{
		ModelID: id, Suite: "test", QuantLabel: "Q4", Quality: 0.75, NGraded: 20,
		SpeedTokensPerSec: 40, CapturedAt: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
		Method: "empirical_calibration",
	}
	updated, err := ApplyCalibration(data, []CalibrationRecord{record})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := loadManifest(updated, "test")
	if err != nil {
		t.Fatal(err)
	}
	row, ok := cat.LookupModel(id)
	if !ok || !row.Fast || !row.ExactPinOnly || row.Power != 5 {
		t.Fatalf("unexpected eligibility after calibration: %+v", row)
	}
	require.Equal(t, []CalibrationRecord{record}, row.Calibration)
}

func TestCalibrationRoundTripsSection3Evidence(t *testing.T) {
	const data = `version: 5
catalog_version: test
policies:
  default: {min_power: 1, max_power: 10}
models:
  test-model: {power: 5, cost_input_per_m: 0}
`
	const input = `{
		"model_id": "test-model",
		"suite": "test",
		"quality": 0.75,
		"n_graded": 20,
		"captured_at": "2026-01-02T03:04:05Z",
		"method": "empirical_calibration",
		"power": 7,
		"axes": {"reasoning": 0, "coding": 0.75, "long_context": null},
		"axis_coverage": "2/5",
		"telemetry": {
			"ttft_p50_ms": 120,
			"decode_tps_p50": null,
			"cache_hit_rate": 0,
			"reasoning_token_share": null
		},
		"evidence_run_ids": ["test-run-a", "test-run-b"]
	}`
	var record CalibrationRecord
	require.NoError(t, json.Unmarshal([]byte(input), &record))

	updated, err := ApplyCalibration([]byte(data), []CalibrationRecord{record})
	require.NoError(t, err)
	require.Contains(t, string(updated), "cost_input_per_m: 0")
	cat, err := loadManifest(updated, "test")
	require.NoError(t, err)
	row, ok := cat.LookupModel("test-model")
	require.True(t, ok)
	require.Equal(t, 5, row.Power)
	require.Len(t, row.Calibration, 1)
	encoded, err := json.Marshal(row.Calibration[0])
	require.NoError(t, err)
	require.JSONEq(t, input, string(encoded))

	reapplied, err := ApplyCalibration(updated, []CalibrationRecord{record})
	require.NoError(t, err)
	require.Equal(t, updated, reapplied)

	record.EvidenceRunIDs = []string{"different-test-run"}
	_, err = ApplyCalibration(updated, []CalibrationRecord{record})
	require.ErrorContains(t, err, "conflicting measurements")
}
