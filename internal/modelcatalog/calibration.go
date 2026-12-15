package modelcatalog

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// CalibrationRecord describes measurements of a model on a particular benchmark suite.
type CalibrationRecord struct {
	ModelID           string    `json:"model_id" yaml:"model_id"`
	QuantLabel        string    `json:"quant_label,omitempty" yaml:"quant_label,omitempty"`
	Quality           float64   `json:"quality" yaml:"quality"`
	NGraded           int       `json:"n_graded" yaml:"n_graded"`
	SpeedTokensPerSec float64   `json:"speed_tokens_per_sec,omitempty" yaml:"speed_tokens_per_sec,omitempty"`
	Suite             string    `json:"suite" yaml:"suite"`
	CapturedAt        time.Time `json:"captured_at" yaml:"captured_at"`
	Method            string    `json:"method" yaml:"method"`
}

// ApplyCalibration merges timestamped benchmark measurements into a manifest.
// Each model retains the latest evidence for each suite and quantization.
func ApplyCalibration(data []byte, records []CalibrationRecord) ([]byte, error) {
	catalog, err := loadManifest(data, "calibration input")
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		record.ModelID = strings.TrimSpace(record.ModelID)
		record.QuantLabel = strings.TrimSpace(record.QuantLabel)
		record.Suite = strings.TrimSpace(record.Suite)
		record.CapturedAt = record.CapturedAt.UTC()
		entry, ok := catalog.manifest.Models[record.ModelID]
		if !ok {
			return nil, fmt.Errorf("calibration: unknown model %q", record.ModelID)
		}
		if record.Suite == "" || record.CapturedAt.IsZero() || record.Method != "empirical_calibration" ||
			record.NGraded <= 0 || !finiteNonnegative(record.Quality) || !finiteNonnegative(record.SpeedTokensPerSec) {
			return nil, fmt.Errorf("calibration: invalid measurement for %q in suite %q", record.ModelID, record.Suite)
		}
		index := slices.IndexFunc(entry.Calibration, func(existing CalibrationRecord) bool {
			return existing.Suite == record.Suite && existing.QuantLabel == record.QuantLabel
		})
		if index < 0 {
			entry.Calibration = append(entry.Calibration, record)
		} else if record.CapturedAt.After(entry.Calibration[index].CapturedAt) {
			entry.Calibration[index] = record
		} else if record.CapturedAt.Equal(entry.Calibration[index].CapturedAt) && record != entry.Calibration[index] {
			return nil, fmt.Errorf("calibration: conflicting measurements for %q in suite %q at %s", record.ModelID, record.Suite, record.CapturedAt)
		}
		catalog.manifest.Models[record.ModelID] = entry
	}
	return yaml.Marshal(catalog.manifest)
}

func finiteNonnegative(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0)
}
