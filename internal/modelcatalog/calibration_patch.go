package modelcatalog

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const measuredPowerMethod = "fizbench-calibrate/v1"

type calibrationPatch struct {
	ManifestVersion float64           `yaml:"manifest_version"`
	CatalogVersion  string            `yaml:"catalog_version"`
	Patches         []modelPowerPatch `yaml:"patches"`
}

type modelPowerPatch struct {
	Model            string          `yaml:"model"`
	Power            float64         `yaml:"power"`
	PowerProvenance  PowerProvenance `yaml:"power_provenance"`
	BenchmarkAsOf    string          `yaml:"benchmark_as_of"`
	SWEBenchVerified *float64        `yaml:"swe_bench_verified"`
	LiveCodeBench    *bool           `yaml:"live_code_bench"`
}

// ApplyCalibrationPatch applies a fizbench --output patch (YAML or JSON) to
// existing catalog entries. Routing power requires the measured exporter method.
func ApplyCalibrationPatch(data, patchData []byte) ([]byte, error) {
	d := yaml.NewDecoder(bytes.NewReader(patchData))
	d.KnownFields(true)
	var patch calibrationPatch
	if err := d.Decode(&patch); err != nil {
		return nil, fmt.Errorf("calibration patch: decode: %w", err)
	}
	var extra yaml.Node
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("calibration patch: expected a single document")
	}
	if patch.ManifestVersion != maxSchemaVersion || !calibrationDate(patch.CatalogVersion) || patch.Patches == nil {
		return nil, fmt.Errorf("calibration patch: expected manifest_version %d, a catalog_version date, and a patches list", maxSchemaVersion)
	}
	catalog, err := loadManifest(data, "calibration patch input")
	if err != nil {
		return nil, err
	}
	updates := make(map[string]map[string]any, len(patch.Patches))
	for _, row := range patch.Patches {
		id := strings.TrimSpace(row.Model)
		if _, ok := catalog.manifest.Models[id]; !ok {
			return nil, fmt.Errorf("calibration patch: unknown model %q", id)
		}
		if _, ok := updates[id]; ok {
			return nil, fmt.Errorf("calibration patch: duplicate model %q", id)
		}
		provenance := row.PowerProvenance
		if provenance.Method != measuredPowerMethod {
			return nil, fmt.Errorf("calibration patch: model %q requires measured provenance %q (got %q)", id, measuredPowerMethod, provenance.Method)
		}
		if row.Power < 1 || row.Power > 10 || row.Power != math.Trunc(row.Power) ||
			!calibrationDate(row.BenchmarkAsOf) || !calibrationDate(provenance.Recency) ||
			strings.TrimSpace(provenance.DeploymentClass) == "" || len(provenance.Benchmarks) == 0 ||
			!finiteNonnegative(provenance.CostInputPerM) || !finiteNonnegative(provenance.CostOutputPerM) {
			return nil, fmt.Errorf("calibration patch: invalid power or provenance for model %q", id)
		}
		for name, score := range provenance.Benchmarks {
			if !finiteNonnegative(score) || score > 100 {
				return nil, fmt.Errorf("calibration patch: invalid benchmark %q for model %q", name, id)
			}
		}
		fields := map[string]any{
			"power":            int(row.Power),
			"power_provenance": provenance,
			"benchmark_as_of":  row.BenchmarkAsOf,
		}
		if row.SWEBenchVerified != nil {
			if !finiteNonnegative(*row.SWEBenchVerified) {
				return nil, fmt.Errorf("calibration patch: invalid swe_bench_verified for model %q", id)
			}
			fields["swe_bench_verified"] = *row.SWEBenchVerified
		}
		if row.LiveCodeBench != nil {
			// fizbench exports a boolean indicator. The catalog stores a score.
			score := 0
			if *row.LiveCodeBench {
				score = 1
			}
			fields["live_code_bench"] = score
		}
		updates[id] = fields
	}
	return updateCalibrationManifest(data, updates)
}

func calibrationDate(value string) bool {
	_, err := time.Parse(time.DateOnly, value)
	return err == nil
}
