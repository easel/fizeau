package modelcatalog

import (
	"testing"
	"time"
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
	if len(row.Calibration) != 1 || row.Calibration[0] != record {
		t.Fatalf("unexpected measurements: %+v", row.Calibration)
	}
}
